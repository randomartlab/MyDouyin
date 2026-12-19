package dy

import (
	"encoding/base64"
	"fmt"
	"time"
)

// Look up the page's IM dependencies by their protocol names. Webpack module
// numbers and export names change between Douyin builds.
const imModulesJS = `
let req;
if (location.origin === "https://www.douyin.com" && window.webpackChunkdouyin_web) {
  window.webpackChunkdouyin_web.push([["md_im_" + Date.now()], {}, r => { req = r; }]);
}
const find = (marker, match) => {
  for (const [id, factory] of Object.entries(req && req.m || {})) {
    if (!String(factory).includes(marker)) continue;
    const value = Object.values(req(id)).find(match);
    if (value) return value;
  }
};
`

func imSendScript(req pb, deadline time.Time, refresh bool) string {
	return fmt.Sprintf("const payload = %q;\nconst deadline = %d, refresh = %t;\n", base64.StdEncoding.EncodeToString(req), deadline.UnixMilli(), refresh) + imSendJS
}

// Keep the device identity inside the signed-in page. Ask the SDK to return
// challenges to us so the hidden page never starts an interactive login.
const imSendJS = waitForSigningJS + `
if (!signingReady || Date.now() >= deadline) return {problem: "page"};
` + imModulesJS + `
const identity = find("getIdentitySecurityTokenRequest", v => v && typeof v.instance === "function");
const proto = find("SendMessageRequestBody=", v => v && v.Request && v.Request.decode);
if (!identity || !proto) return {problem: "page"};
const message = proto.Request.decode(Uint8Array.from(atob(payload), c => c.charCodeAt(0)));
try {
  const sdk = identity.instance({aid: 6383});
  const info = await sdk.getIdentitySecurityToken({scene: "web_im", skip_verify: true}, refresh);
  // Match the browser metadata the web IM plugins add to the protobuf.
  Object.assign(message.headers, {
    deviceId: message.device_id,
    user_agent: navigator.userAgent,
    cookie_enabled: String(navigator.cookieEnabled),
    browser_language: navigator.language,
    browser_platform: navigator.platform,
    browser_name: navigator.appCodeName,
    browser_version: navigator.appVersion,
    browser_online: String(navigator.onLine),
    screen_width: String(screen.width),
    screen_height: String(screen.height),
    referer: document.referrer,
    timezone_name: Intl.DateTimeFormat().resolvedOptions().timeZone,
    identity_security_token: info.identity_security_param || "",
    identity_security_device_id: String(info.real_device_id || ""),
    identity_security_aid: "6383"
  });
} catch (err) {
  const data = err.data || {};
  const headers = data.rawData && data.rawData.headers || {};
  return {problem: data.is_zti_timeout_error ? "clock" : "identity",
          passport: headers["x-tt-verify-passport-decision"], captcha: headers["x-vc-bdturing-parameters"]};
}
const bytes = proto.Request.encode(message).finish();
// Eval can time out while the page is still awaiting the identity SDK.
const remaining = deadline - Date.now() - 1000;
if (remaining <= 0) return {problem: "page"};
return await new Promise(resolve => {
  const xhr = new XMLHttpRequest();
  xhr.open("POST", "https://imapi.douyin.com/v1/message/send");
  xhr.withCredentials = true;
  xhr.responseType = "arraybuffer";
  xhr.timeout = Math.min(15000, remaining);
  xhr.setRequestHeader("Content-Type", "application/x-protobuf");
  xhr.setRequestHeader("Accept", "application/x-protobuf");
  xhr.onloadend = () => {
    let binary = "";
    for (const b of new Uint8Array(xhr.response)) binary += String.fromCharCode(b);
    resolve({http: xhr.status, body: btoa(binary),
             passport: xhr.getResponseHeader("x-tt-verify-passport-decision"),
             captcha: xhr.getResponseHeader("x-vc-bdturing-parameters")});
  };
  xhr.send(bytes);
});`

// IMVerifyError carries the actual challenge, including when the gateway
// embedded decision_conf in the message receipt instead of a response header.
type IMVerifyError struct{ parameters, uid string }

func newIMVerifyError(decision string) *IMVerifyError {
	return &IMVerifyError{parameters: base64.StdEncoding.EncodeToString([]byte(decision))}
}

func (e *IMVerifyError) Error() string { return ErrVerify.Error() }
func (e *IMVerifyError) Unwrap() error { return ErrVerify }

// The SDK calls request on success. It must never replay a DM automatically.
func (e *IMVerifyError) Script() string {
	return imModulesJS + `
while (!(innerWidth > 0 && innerHeight > 0)) await new Promise(r => setTimeout(r, 100));
const verify = find("CheckCaptureSMS", v => typeof v === "function" &&
  String(v).includes("x-vc-bdturing-parameters") && String(v).includes("CheckCaptureSMS"));
if (!verify) return false;
const headers = {"x-vc-bdturing-parameters": ` + strconvQuote(e.parameters) + `};
try {
  const result = await verify({request: () => true}, {headers, config: {url: ""}}, {uid: ` + strconvQuote(e.uid) + `});
  return result === true;
} catch (err) { return false; }`
}
