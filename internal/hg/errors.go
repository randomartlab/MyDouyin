package hg

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/beilunyang/openhongguo/sdk"
)

type ErrorKind int

const (
	ErrKindNone ErrorKind = iota
	ErrKindAnonymousLimited
	ErrKindDeviceRejected
	ErrKindSignerUnavailable
	ErrKindRateLimited
	ErrKindContentUnavailable
	ErrKindCodecUnsupported
	ErrKindNetwork
	ErrKindOther
)

type ErrorInfo struct {
	Kind            ErrorKind
	Message         string
	Retryable       bool
	CanResetDevice  bool
	CanOpenSettings bool
	// CanInstallCodec offers the one-click install of Microsoft's free HEVC
	// Video Extension: Hongguo serves every quality as HEVC only.
	CanInstallCodec bool
	// Code is Media Foundation's HRESULT where it found no decoder: what to
	// go on when the extension is in and the episode still fails (#52).
	Code uint32
	// CodecUnlicensed: the installed HEVC extension failed Windows' license
	// check, so the install first removes it (#84).
	CodecUnlicensed bool
	// UnsupportedCodec is non-empty (for example "bytevc2") when every stream
	// Hongguo returned uses a codec the built-in system player cannot decode,
	// so callers show an external-player / copy-URL fallback instead of HEVC
	// extension guidance (#486).
	UnsupportedCodec string
}

// UnsupportedCodecError reports that every stream returned for an episode uses
// a video codec the system's built-in decoder does not support (for example
// bytevc2 / H.266 / VVC).
type UnsupportedCodecError struct {
	Codec string
	Code  uint32
	Cause error
}

func (e *UnsupportedCodecError) Error() string {
	if e == nil {
		return "hg: unsupported video codec"
	}
	codec := strings.TrimSpace(e.Codec)
	if codec == "" {
		codec = "bytevc2"
	}
	if e.Cause != nil {
		return fmt.Sprintf("hg: unsupported video codec %s: %v", codec, e.Cause)
	}
	return fmt.Sprintf("hg: unsupported video codec %s", codec)
}

func (e *UnsupportedCodecError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

func ClassifyError(err error) ErrorInfo {
	if err == nil {
		return ErrorInfo{Kind: ErrKindNone}
	}
	mf, isMF := parseMFFailure(err)
	var gw *PlaybackGatewayError
	isGatewayErr := errors.As(err, &gw)
	var uc *UnsupportedCodecError
	isUnsupportedCodec := errors.As(err, &uc)

	switch {
	case isUnsupportedCodec:
		codec := strings.TrimSpace(uc.Codec)
		if codec == "" {
			codec = "bytevc2"
		}
		msg := "该集仅提供 ByteVC2（H.266/VVC）编码，系统内置解码器暂不支持。可点「用外部播放器打开」（如 mpv / PotPlayer / VLC）或「复制播放地址」播放"
		if !isByteVC2Codec(codec) {
			msg = fmt.Sprintf("该集仅提供 %s 编码，系统内置解码器暂不支持。可点「用外部播放器打开」或「复制播放地址」播放", codec)
		}
		return ErrorInfo{
			Kind:             ErrKindCodecUnsupported,
			Message:          msg,
			Retryable:        true,
			UnsupportedCodec: codec,
			Code:             uc.Code,
		}
	case errors.Is(err, sdk.ErrSignerUnavailable):
		return ErrorInfo{
			Kind:            ErrKindSignerUnavailable,
			Message:         "签名服务不可用，请检查红果签名设置或稍后重试",
			Retryable:       true,
			CanOpenSettings: true,
		}
	case errors.Is(err, sdk.ErrSignatureRejected):
		return ErrorInfo{
			Kind:            ErrKindSignerUnavailable,
			Message:         "请求签名被拒绝，请检查签名服务设置",
			Retryable:       false,
			CanOpenSettings: true,
		}
	case errors.Is(err, sdk.ErrDeviceRejected):
		return ErrorInfo{
			Kind:           ErrKindDeviceRejected,
			Message:        "匿名设备已被拒绝，请重置设备后重试",
			Retryable:      true,
			CanResetDevice: true,
		}
	case isGatewayErr && gw != nil && gw.transientFailure:
		return ErrorInfo{
			Kind:            ErrKindNetwork,
			Message:         "部分播放线路返回空响应，其他线路连接失败或服务异常，请稍后重试",
			Retryable:       true,
			CanOpenSettings: true,
		}
	case isGatewayErr:
		msg := "匿名访问受限，可尝试重置设备或配置签名服务"
		if logID := gw.LastLogID(); logID != "" {
			msg = "匿名访问受限（播放网关返回空响应，logid: " + logID + "），可尝试重置设备或配置签名服务"
		}
		return ErrorInfo{
			Kind:            ErrKindAnonymousLimited,
			Message:         msg,
			Retryable:       true,
			CanResetDevice:  true,
			CanOpenSettings: true,
		}
	case errors.Is(err, sdk.ErrAnonymousLimited):
		return ErrorInfo{
			Kind:            ErrKindAnonymousLimited,
			Message:         "匿名访问受限，可尝试重置设备或配置签名服务",
			Retryable:       true,
			CanResetDevice:  true,
			CanOpenSettings: true,
		}
	case errors.Is(err, sdk.ErrAuthenticationRequired), errors.Is(err, sdk.ErrChallengeRequired):
		return ErrorInfo{
			Kind:            ErrKindAnonymousLimited,
			Message:         "当前内容需要验证或登录，匿名模式暂不可访问",
			Retryable:       false,
			CanResetDevice:  true,
			CanOpenSettings: true,
		}
	case errors.Is(err, sdk.ErrRateLimited):
		return ErrorInfo{
			Kind:      ErrKindRateLimited,
			Message:   "请求过于频繁，请稍后再试",
			Retryable: true,
		}
	case errors.Is(err, sdk.ErrContentUnavailable), errors.Is(err, sdk.ErrAlbumUnavailable):
		return ErrorInfo{
			Kind:      ErrKindContentUnavailable,
			Message:   "内容不存在、已下架或暂不可观看",
			Retryable: false,
		}
	case errors.Is(err, sdk.ErrDRMProtected):
		return ErrorInfo{
			Kind:      ErrKindContentUnavailable,
			Message:   "该集受加密保护，暂时无法解析播放密钥",
			Retryable: false,
		}
	case isMediaFoundationMissing(err):
		return ErrorInfo{
			Kind:      ErrKindCodecUnsupported,
			Message:   "当前系统缺少媒体播放组件（Media Foundation），Windows N/KN 版请安装 Media Feature Pack",
			Retryable: false,
		}
	case isMF && mf.httpStatus() != 0:
		return ErrorInfo{
			Kind:            ErrKindNetwork,
			Message:         fmt.Sprintf("视频地址请求失败（CDN 返回 HTTP %d），请重试", mf.httpStatus()),
			Retryable:       true,
			CanOpenSettings: true,
		}
	case isMF && mf.codecMissing():
		return ErrorInfo{
			Kind:            ErrKindCodecUnsupported,
			Message:         fmt.Sprintf("Windows 无法解码这集 HEVC 视频（%#x）。如果还没装 HEVC 视频扩展，可以点「一键安装」。已装好仍报错，请按项目 README 的 Windows 红果诊断步骤收集日志", mf.hr),
			Retryable:       true,
			CanInstallCodec: true,
			Code:            mf.hr,
		}
	case isMF && mf.extensionUnlicensed():
		return ErrorInfo{
			Kind:            ErrKindCodecUnsupported,
			Message:         fmt.Sprintf("装着的 HEVC 视频扩展没通过 Windows 的授权校验（%#x），多半是从第三方网站下载的付费版。点「一键修复」会卸掉它，换装微软免费的设备制造商版，装好自动接着播", mf.hr),
			Retryable:       true,
			CanInstallCodec: true,
			CodecUnlicensed: true,
			Code:            mf.hr,
		}
	case isMF && mf.appRepositoryUnreadable():
		return ErrorInfo{
			Kind:      ErrKindCodecUnsupported,
			Message:   fmt.Sprintf("Windows 读不出 HEVC 视频扩展的注册信息（%#x）。请到 设置 › 应用 › HEVC 视频扩展 › 高级选项 点「修复」或「重置」后重启 MyDouyin；不行再卸载重装扩展，或以管理员身份运行 sfc /scannow", mf.hr),
			Retryable: true,
		}
	case isMF && (mf.code == mfErrAborted || mf.code == mfErrNetwork), isNoPictureStall(err):
		return ErrorInfo{
			Kind:            ErrKindNetwork,
			Message:         "视频流中断或长时间无画面，请重试；若 Windows 持续黑屏请检查是否已安装「HEVC 视频扩展」",
			Retryable:       true,
			CanOpenSettings: true,
		}
	case isMF:
		return ErrorInfo{
			Kind:      ErrKindOther,
			Message:   fmt.Sprintf("视频播放失败（Media Foundation 错误 %d，%#x），请重试", mf.code, mf.hr),
			Retryable: true,
		}
	case isNetworkError(err):
		return ErrorInfo{
			Kind:            ErrKindNetwork,
			Message:         "网络连接失败或超时，请检查网络或直连代理设置",
			Retryable:       true,
			CanOpenSettings: true,
		}
	case errors.Is(err, context.Canceled):
		return ErrorInfo{
			Kind:      ErrKindNetwork,
			Message:   "请求已取消",
			Retryable: true,
		}
	default:
		return ErrorInfo{
			Kind:      ErrKindOther,
			Message:   err.Error(),
			Retryable: sdk.Retryable(err),
		}
	}
}

func isNetworkError(err error) bool {
	if errors.Is(err, sdk.ErrTransport) || errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		return true
	}
	var urlErr *url.Error
	return errors.As(err, &urlErr)
}

// isMediaFoundationMissing matches mygo's video.ErrUnsupported by its text,
// as hg does not import the UI: mygo wraps it around every way Windows lacks
// a media framework (no mfplat.dll on an N edition, MFStartup failing, no
// media engine registered).
func isMediaFoundationMissing(err error) bool {
	return strings.Contains(err.Error(), "the system has no media framework that plays video")
}

func isNoPictureStall(err error) bool {
	return strings.Contains(err.Error(), "the stream sent no picture for")
}

// MF_MEDIA_ENGINE_ERR codes.
const (
	mfErrAborted = 1
	mfErrNetwork = 2
)

// mfFailure is a failure Media Foundation reported while playing, which mygo
// words as "could not play the video (error <code>, <hresult>)": code is the
// MF_MEDIA_ENGINE_ERR (1 aborted, 2 network, 3 decode, 4 source not
// supported) and hr the HRESULT behind it, which tells the cause.
type mfFailure struct {
	code int
	hr   uint32
}

// Source Reader reports the same HRESULT without a Media Engine error code.
var mfFailurePattern = regexp.MustCompile(`(?:could not play the video \(error (\d+), |media: set RGB32 output failed \()0x([0-9a-fA-F]{1,8})\)`)

func parseMFFailure(err error) (mfFailure, bool) {
	m := mfFailurePattern.FindStringSubmatch(err.Error())
	if m == nil {
		return mfFailure{}, false
	}
	code, _ := strconv.Atoi(m[1])
	hr, _ := strconv.ParseUint(m[2], 16, 32)
	return mfFailure{code: code, hr: uint32(hr)}, true
}

// httpStatus is the status an HRESULT of FACILITY_HTTP (0x8019xxxx) carries,
// as the 403 or 404 of an expired CDN address; 0 for any other HRESULT.
func (f mfFailure) httpStatus() int {
	if f.hr&0xffff0000 == 0x80190000 {
		return int(f.hr & 0xffff)
	}
	return 0
}

// appRepositoryUnreadable reports an HRESULT of FACILITY_SQLITE (0x87AFxxxx,
// as 0x87af010a SQLITE_IOERR_READ in #66): Windows failed reading the SQLite
// store where it keeps the HEVC extension's package registration, so a retry
// or the one-click install, which skips a package already there, cannot help.
func (f mfFailure) appRepositoryUnreadable() bool {
	return f.hr&0xffff0000 == 0x87af0000
}

// extensionUnlicensed reports that Windows refused the codec extension's
// package: MF_E_MEDIA_EXTENSION_PACKAGE_LICENSE_INVALID, as the paid HEVC
// extension sideloaded without a purchase gives (#84), or its integrity check
// failing. A retry cannot help; replacing the package can.
func (f mfFailure) extensionUnlicensed() bool {
	const (
		integrityCheckFailed = 0xc00db3b2 // MF_E_MEDIA_EXTENSION_PACKAGE_INTEGRITY_CHECK_FAILED
		licenseInvalid       = 0xc00db3b3 // MF_E_MEDIA_EXTENSION_PACKAGE_LICENSE_INVALID
	)
	return f.hr == integrityCheckFailed || f.hr == licenseInvalid
}

// codecMissing reports that no decoder took the stream on: Windows found no
// MFT for its format, or the one it found refused the format.
func (f mfFailure) codecMissing() bool {
	const (
		topoCodecNotFound = 0xc00d5212 // MF_E_TOPO_CODEC_NOT_FOUND
		invalidMediaType  = 0xc00d36b4 // MF_E_INVALIDMEDIATYPE
	)
	return f.hr == topoCodecNotFound || f.hr == invalidMediaType
}
