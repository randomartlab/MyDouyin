package plugin

import (
	"encoding/json"
	"testing"
)

// TestXHSCmpUpstream pins the 0101 tier (login/activate) signature. The 0301
// golden vector in TestXHSSignGoldenVector never touches MNS0101_KEYSTREAM,
// which once shipped 3 base64 characters short and failed every request
// with 406. The values are pinned from the code that passed the live
// login/activate check on 2026-12-17, after PROGRESS's byte comparison with
// upstream sign.js on this same fixed input.
func TestXHSCmpUpstream(t *testing.T) {
	inst := openXHSInstance(t)
	raw, err := callXHSHook(t, inst, "cmpUpstream")
	if err != nil {
		t.Fatalf("cmpUpstream: %v", err)
	}
	var got struct{ X3, XS, XSC string }
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("unmarshal %s: %v", raw, err)
	}
	const (
		wantX3  = "mns0101_oGOkCF3H3WhiW9PpnbYIIvZHRi0i9Y9NiPOx6/421IlSZ+bG2nWj/oPWRD+pJ5uSyov+NwltHSZxJf0Qpk97RWgD7WyRDR4iHjBJPOY2HvFFkK9LQISSh76Jdchlwom6xw6OWiBMHcXLI1KKwfoxQMW1oJxii5jRBm+Xty4XPdL0MaGTLNlhB+iIwSHDExlcI1hb0K"
		wantXS  = "XYS_2UQhPsHCH0c1+shAHjIj2erjwjQhyoPTqBPT49pjHjIj2eHjwjQgynEDJ74AHjIj2ePjwjQTJdPIP/Zlg9Ro/9Tez0+HPM4iypqELom1GSSQag8yabQkPBDEn/SwypmO2eG6+eHlanl/njTjzAQ1p9i6JMmgLDc3qriM4p+EJ7G3/d4V4rY/ndYt80mzqBVE+MQg8Fc7p7SazbHFyLYxcDkc/MDUao8BzfTNwLlzap+/yeq9afz0yBl7J9F92oq9/M4kcDMHGMYPa/bNa74fJ7Yz/pqlJFkhynDMySQsJaTG4oDFnbmD/em+GL4L/rEVyrH3yLS7LFYrzgYVGFDlyBHIaUHVHdWFH0ijJ9Qx8n+FHjIj2eLjwjHFG9HU+e8jGnz0G9rA+0GA+BPM8Bb0+AGIP0GlwerIwaQR"
		wantXSC = "2UQAPsHC+aIjqArjwjHjNsQhPsHCH0rjNsQhPaHCH0c1+shAHjIj2eHjwjQgynEDJ74AHjIj2ePjwjQhyoPTqBPT49pjHjIj2ecjwjH9N0GFN0ZjNsQh+aHCH0bYP04fw/zSP9Hhy9h7G0+iJ0qAJ7Ql49Ql+drMy9E0Pnz94e+kP0Sh+/ZIPeZEP0c9P0HjNsQh+jHCHjHVHdW7H0ijHjIj2eWjwfEMJBIVHdWEH0iTw/Plw/LFwePANsQhP/Zjw0PVHdWlPaHCHfE6qfMYJsHVHdWlPjHCHfEMJBIvP/qE+AHAPeP7weDAPaQR"
	)
	if got.X3 != wantX3 {
		t.Errorf("x3 (mns0101) mismatch\n got: %s\nwant: %s", got.X3, wantX3)
	}
	if got.XS != wantXS {
		t.Errorf("x-s mismatch\n got: %s\nwant: %s", got.XS, wantXS)
	}
	if got.XSC != wantXSC {
		t.Errorf("x-s-common mismatch\n got: %s\nwant: %s", got.XSC, wantXSC)
	}
}
