package app

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"douyin/internal/media"

	"github.com/egoist/mygo"
)

// The official CCTV live streams (the VDN "cdrm" paths) carry H5E-encrypted
// H.264 slices. The official web player decrypts them in JavaScript with a
// WASM module; the app's system players cannot. Load the official page in an
// off-screen WebView, create one CNTVModule for the page as the official
// player does (each instance holds 16 MB of WASM memory, and its output does
// not depend on which stream fed it before), initialize it with the official
// media tag, and hand it only the NALs the media proxy pulls from each
// segment. The proxy does the TS/PES walk and rebuild
// (internal/media/h5e_live.go); this file only runs the official module's
// InitPlayer/UpdatePlayer/jsdecLive sequence.
type cctvH5EState struct {
	mu        sync.Mutex
	a         *app
	v         *mygo.WebView
	installed bool
	ready     bool
}

var cctvH5E cctvH5EState

func (a *app) installCCTVH5E() {
	cctvH5E.mu.Lock()
	defer cctvH5E.mu.Unlock()
	cctvH5E.a = a
	if !cctvH5E.installed {
		cctvH5E.installed = true
		media.SetH5EDecryptNals(cctvH5E.decrypt)
	}
}

// cctvH5EInstall is evaluated in the hidden page after the official player's
// scripts have loaded CNTVModule. It defines window.__h5eDec(payload).
// The payload is a sequence of little-endian length-prefixed H.264 NALs. The
// reply is a JSON array of base64 decrypted NALs in the same order.
const cctvH5EInstall = `(async () => {
  for (let i = 0; i < 600; i++) {
    if (typeof CNTVModule === 'function') break;
    await new Promise((resolve) => setTimeout(resolve, 50));
  }
  if (typeof CNTVModule !== 'function') throw new Error('cctv h5e: CNTVModule missing');
  const init = async () => {
    const m = CNTVModule();
    await new Promise((resolve, reject) => {
      m.onRuntimeInitialized = resolve;
      setTimeout(() => reject(new Error('cctv h5e: runtime init timeout')), 20000);
    });
    const tag = '` + media.H5EMediaTag + `';
    const tp = m._jsmalloc(64);
    if (!tp) throw new Error('cctv h5e: jsmalloc failed');
    for (let i = 0; i < tag.length; i++) m.HEAP8[tp + i] = tag.charCodeAt(i);
    for (let i = tag.length; i < 64; i++) m.HEAP8[tp + i] = 0;
    m._CNTV_InitPlayer(tp);
    return { mod: m, tagPtr: tp };
  };
  window.__h5eDec = async function (payloadB64) {
    if (!window.__h5eModule) window.__h5eModule = init();
    let s;
    try {
      s = await window.__h5eModule;
    } catch (e) {
      window.__h5eModule = null;
      throw e;
    }
    const mod = s.mod;
    const tagPtr = s.tagPtr;
    const bin = atob(payloadB64);
    const src = new Uint8Array(bin.length);
    for (let i = 0; i < bin.length; i++) src[i] = bin.charCodeAt(i);
    const dv = new DataView(src.buffer);
    const nals = [];
    let off = 0;
    while (off + 4 <= src.length) {
      const n = dv.getUint32(off, true);
      off += 4;
      if (off + n > src.length) throw new Error('cctv h5e: bad payload');
      nals.push(src.subarray(off, off + n));
      off += n;
    }
    const outs = [];
    const host = 'https://tv.cctv.com';
    for (const nal of nals) {
      const len = nal.length;
      const d = mod._jsmalloc(len + host.length + 64);
      if (!d) throw new Error('cctv h5e: jsmalloc failed');
      mod.HEAPU8.set(nal, d);
      for (let i = 0; i < host.length; i++) mod.HEAPU8[d + len + i] = host.charCodeAt(i);
      for (let i = len + host.length; i < len + host.length + 64; i++) mod.HEAPU8[d + i] = 0;
      const tagv = mod._CNTV_UpdatePlayer(tagPtr) >>> 0;
      const hex = tagv.toString(16).padStart(8, '0');
      for (let i = 0; i < hex.length; i++) {
        if ('0123456'.includes(hex[i])) {
          const fn = mod['_CNTV_jsdecLive' + (7 - i)];
          if (fn) fn(tagPtr, d, len, host.length);
        }
      }
      let ret = mod._CNTV_jsdecLive8(tagPtr, d, len, host.length);
      if (ret < 0 || ret > len) ret = len;
      let s = '';
      for (let i = 0; i < ret; i += 0x8000) {
        s += String.fromCharCode.apply(null, mod.HEAPU8.subarray(d + i, Math.min(d + ret, d + i + 0x8000)));
      }
      outs.push(btoa(s));
      mod._jsfree(d);
    }
    return JSON.stringify(outs);
  };
  return 'ok';
})()`

func (s *cctvH5EState) decrypt(nals [][]byte) ([][]byte, error) {
	if len(nals) == 0 {
		return nil, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	p, err := s.pageLocked(ctx)
	if err != nil {
		return nil, err
	}

	var payload bytes.Buffer
	for _, n := range nals {
		var b [4]byte
		binary.LittleEndian.PutUint32(b[:], uint32(len(n)))
		payload.Write(b[:])
		payload.Write(n)
	}
	enc := base64.StdEncoding.EncodeToString(payload.Bytes())
	expr := fmt.Sprintf("(async () => await window.__h5eDec(%q))()", enc)
	out, err := p.EvalContext(ctx, expr)
	if err != nil {
		// A reload of the hidden page drops the helper and its module; let the
		// next call install it again.
		s.ready = false
		return nil, fmt.Errorf("cctv h5e: %w", err)
	}
	str, ok := out.(string)
	if !ok {
		return nil, errors.New("cctv h5e: unexpected decryptor output")
	}
	var arr []string
	if err := json.Unmarshal([]byte(str), &arr); err != nil {
		return nil, fmt.Errorf("cctv h5e: %w", err)
	}
	if len(arr) != len(nals) {
		return nil, errors.New("cctv h5e: wrong NAL count")
	}
	res := make([][]byte, len(arr))
	for i, b := range arr {
		dec, err := base64.StdEncoding.DecodeString(b)
		if err != nil {
			return nil, fmt.Errorf("cctv h5e: %w", err)
		}
		res[i] = dec
	}
	return res, nil
}

func (s *cctvH5EState) pageLocked(ctx context.Context) (*mygo.Page, error) {
	if s.v == nil {
		if s.a == nil || s.a.win == nil {
			return nil, errors.New("cctv h5e: window not ready")
		}
		v, err := s.a.win.NewWebView(mygo.WebViewOptions{URL: "https://tv.cctv.com/live/cctv13/"})
		if err != nil {
			return nil, fmt.Errorf("cctv h5e: %w", err)
		}
		v.Page().SetAudioMuted(true)
		s.v = v
		s.ready = false
	}
	p := s.v.Page()
	if s.ready {
		return p, nil
	}
	// The page may still be navigating when the first segment arrives; retry
	// until its scripts have defined CNTVModule and our helper is installed.
	deadline := time.Now().Add(25 * time.Second)
	for {
		if _, err := p.EvalContext(ctx, cctvH5EInstall); err == nil {
			s.ready = true
			// Stop the page's own playback; our private modules only need the
			// loader globals. Best effort, never fatal.
			_, _ = p.EvalContext(ctx, `(() => { try { document.querySelectorAll('video').forEach((v) => { v.muted = true; try { v.pause(); } catch (e) {} }); } catch (e) {} return 'ok'; })()`)
			return p, nil
		}
		if time.Now().After(deadline) {
			return nil, errors.New("cctv h5e: could not install decryptor")
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
}
