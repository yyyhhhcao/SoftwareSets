package dy

// LoginURL shows the login prompt when a session is absent.
const LoginURL = "https://www.douyin.com/user/self"

const captchaFrameSelector = "iframe[src*='/verifycenter/captcha/']"
const captchaSelector = captchaFrameSelector + ", #vc_captcha_wrapper, .captcha_verify_container, .vc-captcha-verify-container, #secsdk-captcha-drag-wrapper"
const secondVerifySelector = "#uc-second-verify *, .second-verify-mask, [class*='second_verify_mask'], [class*='face_auth_mask'], .vc-second-valid-container, .vc-second-valid-mask"
const visibleJS = `
const vis = e => {
  if (!e) return false;
  const r = e.getBoundingClientRect();
  return r.width > 0 && r.height > 0 && getComputedStyle(e).visibility === "visible";
};`

// CaptchaStateJS counts a captcha the page holds even without a box, as
// one whose frame has not loaded yet. The second verification has no
// hidden state of its own, so only a shown one counts.
const CaptchaStateJS = visibleJS + `
const el = document.querySelector("` + captchaSelector + `");
if (el) return getComputedStyle(el).visibility === "hidden" ? "hidden" : "shown";
return [...document.querySelectorAll("` + secondVerifySelector + `")].some(vis) ? "shown" : "none";`

// LoginStateJS reads the login the page shows: its code, the text about it, and
// whether Douyin asks to verify more than the scan. A code that expired is
// renewed, as its 刷新 does. It reads DOM state without patching fetch or XHR
// natives so Douyin's security SDK (uc-secure-tool-detect) does not flag hooks.
const LoginStateJS = visibleJS + `
if (window.__mdSignPage) return { src: "", scanned: false, expired: false, verify: false, signedIn: false, captchaHidden: false };
const captchaHidden = [...document.querySelectorAll("` + captchaFrameSelector + `")].some(e => getComputedStyle(e).visibility === "hidden");
const hasCaptcha = captchaHidden || [...document.querySelectorAll("` + captchaSelector + `")].some(vis)
  || [...document.querySelectorAll("#captcha_container > *")].some(e => e.id !== "nocaptcha-container" && !e.classList.contains("nocaptcha-container") && vis(e));
const hasSecondVerify = [...document.querySelectorAll("` + secondVerifySelector + `")].some(vis);
const img = (hasCaptcha || hasSecondVerify) ? null : [...document.querySelectorAll("img")].find(e => {
  if (!vis(e) || e.closest("#uc-second-verify, .vc-second-valid-container")) return false;
  const r = e.getBoundingClientRect();
  return r.width >= 100 && Math.abs(r.width - r.height) < 8 && e.src && e.src.startsWith("data:image/");
});
let qrPanel = img;
for (let i = 0; i < 4 && qrPanel && qrPanel.parentElement; i++) qrPanel = qrPanel.parentElement;
const near = qrPanel ? qrPanel.innerText || "" : "";
const body = document.body ? document.body.innerText : "";
const scanAvatar = document.getElementById("douyin_login_comp_scan_code_avatar");
const scanDesc = document.getElementById("douyin_login_comp_scan_code_avatar_desc_id");
const scanText = vis(scanDesc) ? scanDesc.innerText : "";
const expiredEl = document.getElementById("douyin_login_comp_scan_code_qrcode_expired");
const hasExpiredControl = vis(expiredEl);
const expired = !hasCaptcha && !hasSecondVerify && (hasExpiredControl || /失效|过期/.test(near));
if (expired) {
  const scope = hasExpiredControl ? expiredEl : qrPanel;
  const r = [...scope.querySelectorAll("*")].find(e => e.children.length === 0 && /刷新/.test(e.textContent || "") && vis(e)) || (hasExpiredControl ? expiredEl : null);
  if (r) r.click();
}
const profile = document.readyState === "complete" && /抖音号/.test(body) && !/未登录|扫码登录/.test(body);
const verifyText = /身份验证|安全验证|短信验证|二次验证|扫码验证|刷脸验证|验证身份|验证登录密码|接收短信验证码|请使用验证码登录|本次登录需|当前账号未激活/.test(body);
const verify = hasCaptcha || hasSecondVerify || (!img && !profile && verifyText);
const scanned = !expired && !verify && (vis(scanAvatar) || /扫码成功|确认登录|手机上确认|上进行确认|正在登录/.test(near + "\n" + scanText));
const signedIn = !img && !verify && !scanned && !expired && profile;
if (!img && !expired && !verify && !scanned && !signedIn && !window.__mdNoTabClick && !window.__mdQRTabClicked) {
  const tab = [...document.querySelectorAll("button, div, span, li, a")].find(e => e.children.length === 0 && (e.textContent || "").trim() === "扫码登录" && vis(e));
  if (tab) { window.__mdQRTabClicked = true; tab.click(); }
}
return { src: img ? img.src : "", scanned, expired, verify, signedIn, captchaHidden };`

// LoginCheckJS asks Douyin whether the WebView’s session can access its profile.
const LoginCheckJS = `try {
	const resp = await fetch("/aweme/v1/web/user/profile/self/?device_platform=webapp&aid=6383&channel=channel_pc_web", { credentials: "include" });
	const r = await resp.json();
	if (!r || typeof r.status_code !== "number") return "unknown";
	if (r.status_code === 0 && r.user && r.user.sec_uid) return "valid";
	if (r.status_code === 8 || (r.status_code === 0 && (!r.user || !r.user.sec_uid))) return "invalid";
	return "unknown";
} catch {
	return "unknown";
}`
