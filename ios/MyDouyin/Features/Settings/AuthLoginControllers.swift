import CoreImage.CIFilterBuiltins
import Photos
import UIKit
import WebKit

/// The login choices for one platform account: log out or sign in by QR, by the site's own
/// web page, or by pasting cookies. Which ones show follows the core's `CoreAuthState`.
@MainActor
enum AuthLoginFlow {
    /// Signed in: 退出登录 or 重新登录. Signed out: straight to the login methods.
    static func presentAccountActions(for mode: ModeID, store: AppStore, from presenter: UIViewController, anchor: UIView?) {
        guard !store.usesMockData else {
            ToastPresenter.show("演示数据模式下不能登录（内核未链接）", in: presenter)
            return
        }
        let status = store.modeStatuses[mode]
        guard status?.signedIn == true else {
            presentLoginMethods(for: mode, store: store, from: presenter, anchor: anchor)
            return
        }
        let account = status?.accountName.isEmpty == false ? status!.accountName : "已登录"
        let sheet = UIAlertController(title: "\(mode.label) 账号", message: "当前：\(account)", preferredStyle: .actionSheet)
        sheet.addAction(UIAlertAction(title: "退出登录", style: .destructive) { [weak presenter] _ in
            Task {
                do {
                    try await store.logout(mode)
                    if let presenter { ToastPresenter.show("\(mode.label) 已退出登录", in: presenter) }
                } catch {
                    if let presenter { ToastPresenter.show("退出失败：\(error.localizedDescription)", in: presenter) }
                }
            }
        })
        sheet.addAction(UIAlertAction(title: "重新登录", style: .default) { [weak presenter] _ in
            guard let presenter else { return }
            presentLoginMethods(for: mode, store: store, from: presenter, anchor: anchor)
        })
        sheet.addAction(UIAlertAction(title: "取消", style: .cancel))
        present(sheet, from: presenter, anchor: anchor)
    }

    static func presentLoginMethods(for mode: ModeID, store: AppStore, from presenter: UIViewController, anchor: UIView?) {
        let auth = store.authStates[mode] ?? CoreAuthState()
        let web = WebLoginSiteSpec.forMode(mode)
        let sheet = UIAlertController(
            title: "登录 \(mode.label)",
            message: mode.needsProxy ? "需要先在上方配置海外代理" : nil,
            preferredStyle: .actionSheet
        )
        if auth.canQr {
            sheet.addAction(UIAlertAction(title: mode == .youtube ? "设备码登录（Google）" : "扫码登录", style: .default) { [weak presenter] _ in
                presenter?.present(UINavigationController(rootViewController: QRLoginViewController(mode: mode, store: store)), animated: true)
            })
        }
        if auth.canImport, let web {
            sheet.addAction(UIAlertAction(title: "内置网页登录", style: .default) { [weak presenter] _ in
                let nav = UINavigationController(rootViewController: WebLoginViewController(mode: mode, site: web, store: store))
                nav.modalPresentationStyle = .fullScreen
                presenter?.present(nav, animated: true)
            })
        }
        if auth.canImport {
            sheet.addAction(UIAlertAction(title: "导入 Cookie", style: .default) { [weak presenter] _ in
                guard let presenter else { return }
                presentCookieImport(for: mode, store: store, from: presenter)
            })
        }
        guard sheet.actions.count > 0 else {
            ToastPresenter.show("\(mode.label) 暂不支持在本机登录，可在桌面伴侣登录后同步", in: presenter)
            return
        }
        sheet.addAction(UIAlertAction(title: "取消", style: .cancel))
        present(sheet, from: presenter, anchor: anchor)
    }

    /// A raw `Cookie:` header (`a=1; b=2`) or a JSON array of `{name, value, domain…}`.
    static func presentCookieImport(for mode: ModeID, store: AppStore, from presenter: UIViewController) {
        let alert = UIAlertController(
            title: "导入 \(mode.label) Cookie",
            message: "粘贴浏览器里复制的 Cookie 字符串，或导出的 JSON 数组",
            preferredStyle: .alert
        )
        alert.addTextField { field in
            field.placeholder = "sessionid=…; sid_tt=…"
            field.autocapitalizationType = .none
            field.autocorrectionType = .no
            field.text = UIPasteboard.general.hasStrings ? UIPasteboard.general.string : nil
        }
        alert.addAction(UIAlertAction(title: "导入", style: .default) { [weak presenter, weak alert] _ in
            let text = alert?.textFields?.first?.text ?? ""
            let cookies = parseCookies(text, domain: WebLoginSiteSpec.forMode(mode)?.domain ?? "")
            guard !cookies.isEmpty else {
                if let presenter { ToastPresenter.show("没有读到 Cookie", in: presenter) }
                return
            }
            Task {
                do {
                    let state = try await store.importCookies(cookies, for: mode)
                    if let presenter {
                        ToastPresenter.show(state.signedIn ? "\(mode.label) 已登录\(state.account.isEmpty ? "" : "：\(state.account)")" : "Cookie 已导入，但未识别为登录状态", in: presenter)
                    }
                } catch {
                    if let presenter { ToastPresenter.show("导入失败：\(error.localizedDescription)", in: presenter) }
                }
            }
        })
        alert.addAction(UIAlertAction(title: "取消", style: .cancel))
        presenter.present(alert, animated: true)
    }

    static func parseCookies(_ text: String, domain: String) -> [CoreCookie] {
        let trimmed = text.trimmingCharacters(in: .whitespacesAndNewlines)
        if trimmed.hasPrefix("["), let data = trimmed.data(using: .utf8),
           let cookies = try? CoreJSON.decoder().decode([CoreCookie].self, from: data) {
            return cookies.filter { !$0.name.isEmpty && !$0.value.isEmpty }
        }
        let header = trimmed.lowercased().hasPrefix("cookie:") ? String(trimmed.dropFirst(7)) : trimmed
        return header.split(separator: ";").compactMap { pair in
            guard let separator = pair.firstIndex(of: "=") else { return nil }
            let name = pair[..<separator].trimmingCharacters(in: .whitespaces)
            let value = pair[pair.index(after: separator)...].trimmingCharacters(in: .whitespaces)
            guard !name.isEmpty, !value.isEmpty else { return nil }
            return CoreCookie(name: name, value: value, domain: domain.isEmpty ? "" : "." + domain)
        }
    }

    private static func present(_ sheet: UIAlertController, from presenter: UIViewController, anchor: UIView?) {
        if let popover = sheet.popoverPresentationController {
            let source = anchor ?? presenter.view!
            popover.sourceView = source
            popover.sourceRect = anchor?.bounds ?? CGRect(x: source.bounds.midX, y: source.bounds.midY, width: 1, height: 1)
        }
        presenter.present(sheet, animated: true)
    }
}

/// A site whose own login page the app can show (as tv/android WebLoginSite, plus Bilibili).
struct WebLoginSiteSpec: Sendable {
    let domain: String
    let loginURL: URL
    let sessionCookies: Set<String>

    static func forMode(_ mode: ModeID) -> WebLoginSiteSpec? {
        switch mode {
        case .douyin:
            return WebLoginSiteSpec(domain: "douyin.com", loginURL: URL(string: "https://www.douyin.com/user/self")!, sessionCookies: ["sessionid"])
        case .tiktok:
            return WebLoginSiteSpec(domain: "tiktok.com", loginURL: URL(string: "https://www.tiktok.com/login")!, sessionCookies: ["sessionid", "sessionid_ss", "sid_tt"])
        case .fanqie:
            return WebLoginSiteSpec(
                domain: "fanqienovel.com", loginURL: URL(string: "https://fanqienovel.com/main/writer/login")!,
                sessionCookies: ["sessionid", "sessionid_ss", "sid_tt", "sid_guard", "sid_ucp_v1", "ssid_ucp_v1", "tt_sessionid", "uid_tt", "uid_tt_ss"]
            )
        case .ximalaya:
            return WebLoginSiteSpec(domain: "ximalaya.com", loginURL: URL(string: "https://passport.ximalaya.com/page/web/login")!, sessionCookies: ["1&_token", "1%26_token", "_token"])
        case .bili:
            return WebLoginSiteSpec(domain: "bilibili.com", loginURL: URL(string: "https://passport.bilibili.com/login")!, sessionCookies: ["SESSDATA"])
        default:
            return nil
        }
    }

    func owns(host: String) -> Bool {
        let host = host.lowercased()
        return host == domain || host.hasSuffix("." + domain)
    }
}

// MARK: - QR / device-code login

/// POST /api/v1/auth/{mode}/qr/start, then GET …/qr/poll every `pollIntervalSec` until confirmed, expired or failed.
@MainActor
final class QRLoginViewController: UIViewController {
    private let mode: ModeID
    private let store: AppStore
    private let imageView = UIImageView()
    private let hintLabel = UILabel()
    private let statusLabel = UILabel()
    private let codeLabel = UILabel()
    private let copyButton = UIButton(type: .system)
    private let safariButton = UIButton(type: .system)
    private let refreshButton = UIButton(type: .system)
    private let saveButton = UIButton(type: .system)
    private let spinner = UIActivityIndicatorView(style: .large)
    private var pollTask: Task<Void, Never>?
    private var verificationURL: URL?

    init(mode: ModeID, store: AppStore) {
        self.mode = mode
        self.store = store
        super.init(nibName: nil, bundle: nil)
    }

    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    override func viewDidLoad() {
        super.viewDidLoad()
        title = "登录 \(mode.label)"
        view.backgroundColor = Theme.canvas
        navigationItem.leftBarButtonItem = UIBarButtonItem(systemItem: .close, primaryAction: UIAction { [weak self] _ in
            self?.dismiss(animated: true)
        })

        imageView.contentMode = .scaleAspectFit
        imageView.layer.magnificationFilter = .nearest
        imageView.backgroundColor = .white
        imageView.layer.cornerRadius = 16
        imageView.clipsToBounds = true

        hintLabel.font = .systemFont(ofSize: 14)
        hintLabel.textColor = Theme.textSecondary
        hintLabel.numberOfLines = 0
        hintLabel.textAlignment = .center
        statusLabel.font = .systemFont(ofSize: 15, weight: .semibold)
        statusLabel.textColor = Theme.textPrimary
        statusLabel.textAlignment = .center
        statusLabel.numberOfLines = 0
        codeLabel.font = .monospacedSystemFont(ofSize: 28, weight: .bold)
        codeLabel.textColor = Theme.textPrimary
        codeLabel.textAlignment = .center

        copyButton.setTitle("复制验证码", for: .normal)
        copyButton.addAction(UIAction { [weak self] _ in
            UIPasteboard.general.string = self?.codeLabel.text
            if let self { ToastPresenter.show("已复制验证码", in: self) }
        }, for: .touchUpInside)
        safariButton.setTitle("在 Safari 打开", for: .normal)
        safariButton.addAction(UIAction { [weak self] _ in
            if let url = self?.verificationURL { UIApplication.shared.open(url) }
        }, for: .touchUpInside)
        refreshButton.setTitle("刷新二维码", for: .normal)
        refreshButton.addAction(UIAction { [weak self] _ in self?.start() }, for: .touchUpInside)
        // A phone cannot scan its own screen: save the code, then pick it from the album in the site's app.
        saveButton.setTitle("保存二维码到相册", for: .normal)
        saveButton.setImage(UIImage(systemName: "square.and.arrow.down"), for: .normal)
        saveButton.addAction(UIAction { [weak self] _ in self?.saveQRToPhotos() }, for: .touchUpInside)

        let stack = UIStackView(arrangedSubviews: [imageView, spinner, codeLabel, copyButton, saveButton, safariButton, statusLabel, hintLabel, refreshButton])
        stack.axis = .vertical
        stack.alignment = .center
        stack.spacing = 14
        stack.translatesAutoresizingMaskIntoConstraints = false
        view.addSubview(stack)
        NSLayoutConstraint.activate([
            imageView.widthAnchor.constraint(equalToConstant: 240),
            imageView.heightAnchor.constraint(equalToConstant: 240),
            stack.centerXAnchor.constraint(equalTo: view.centerXAnchor),
            stack.centerYAnchor.constraint(equalTo: view.safeAreaLayoutGuide.centerYAnchor),
            stack.leadingAnchor.constraint(greaterThanOrEqualTo: view.layoutMarginsGuide.leadingAnchor),
            stack.trailingAnchor.constraint(lessThanOrEqualTo: view.layoutMarginsGuide.trailingAnchor),
        ])
        start()
    }

    override func viewDidDisappear(_ animated: Bool) {
        super.viewDidDisappear(animated)
        if isBeingDismissed || navigationController?.isBeingDismissed == true {
            pollTask?.cancel()
        }
    }

    private func start() {
        pollTask?.cancel()
        imageView.isHidden = true
        saveButton.isHidden = true
        codeLabel.isHidden = true
        copyButton.isHidden = true
        safariButton.isHidden = true
        refreshButton.isHidden = true
        imageView.alpha = 1
        spinner.isHidden = false
        spinner.startAnimating()
        statusLabel.text = "正在获取二维码…"
        hintLabel.text = nil
        let mode = self.mode
        pollTask = Task { [weak self] in
            guard let self else { return }
            do {
                let client = try await self.store.client()
                let session = try await client.qrStart(mode: mode)
                guard !Task.isCancelled else { return }
                self.show(session)
                try await self.poll(client: client, mode: mode, session: session)
            } catch is CancellationError {
            } catch {
                self.finish(failed: error.localizedDescription)
            }
        }
    }

    private func show(_ session: CoreQRStart) {
        spinner.stopAnimating()
        spinner.isHidden = true
        hintLabel.text = session.hint.isEmpty ? "用 \(self.mode.label) App 扫一扫，并在手机上确认" : session.hint
        statusLabel.text = "等待扫码"
        if !session.userCode.isEmpty {
            codeLabel.text = session.userCode
            codeLabel.isHidden = false
            copyButton.isHidden = false
        }
        verificationURL = URL(string: session.verificationUrl)
        safariButton.isHidden = verificationURL == nil
        showQR(session.qrUrl.isEmpty ? session.verificationUrl : session.qrUrl)
    }

    private func showQR(_ text: String) {
        guard !text.isEmpty else { return }
        let filter = CIFilter.qrCodeGenerator()
        filter.message = Data(text.utf8)
        filter.correctionLevel = "M"
        guard let output = filter.outputImage?.transformed(by: CGAffineTransform(scaleX: 10, y: 10)),
              let cgImage = CIContext().createCGImage(output, from: output.extent) else { return }
        imageView.image = UIImage(cgImage: cgImage)
        imageView.isHidden = false
        saveButton.isHidden = false
    }

    /// The code on a white margin, which scanners need to find it in a saved picture.
    static func paddedForSaving(_ code: UIImage) -> UIImage {
        let margin = max(code.size.width, code.size.height) * 0.12
        let size = CGSize(width: code.size.width + margin * 2, height: code.size.height + margin * 2)
        let format = UIGraphicsImageRendererFormat()
        format.scale = 1
        return UIGraphicsImageRenderer(size: size, format: format).image { context in
            UIColor.white.setFill()
            context.fill(CGRect(origin: .zero, size: size))
            code.draw(in: CGRect(x: margin, y: margin, width: code.size.width, height: code.size.height))
        }
    }

    private func saveQRToPhotos() {
        guard let code = imageView.image else { return }
        let picture = Self.paddedForSaving(code)
        let label = mode.label
        PHPhotoLibrary.requestAuthorization(for: .addOnly) { status in
            guard status == .authorized || status == .limited else {
                Task { @MainActor [weak self] in
                    guard let self else { return }
                    ToastPresenter.show("没有相册写入权限，请在系统设置里允许 MyDouyin 添加照片", in: self)
                }
                return
            }
            PHPhotoLibrary.shared().performChanges({
                PHAssetChangeRequest.creationRequestForAsset(from: picture)
            }, completionHandler: { saved, error in
                Task { @MainActor [weak self] in
                    guard let self else { return }
                    ToastPresenter.show(
                        saved ? "已保存，打开\(label) App 扫一扫并从相册选取" : "保存失败：\(error?.localizedDescription ?? "未知错误")",
                        in: self
                    )
                }
            })
        }
    }

    private func poll(client: CoreClient, mode: ModeID, session: CoreQRStart) async throws {
        var interval = max(session.pollIntervalSec, 1)
        let deadline = Date().addingTimeInterval(TimeInterval(max(session.expiresInSec, 30)))
        while !Task.isCancelled {
            try await Task.sleep(for: .seconds(interval))
            guard Date() < deadline else {
                finish(failed: "二维码已过期")
                return
            }
            let result = try await client.qrPoll(mode: mode, sessionId: session.sessionId)
            if result.slowDown { interval += 5 }
            if !result.qrUrl.isEmpty { showQR(result.qrUrl) }
            switch result.status {
            case "scanned":
                statusLabel.text = "已扫码，请在手机上确认"
            case "confirmed":
                await store.refreshModeStatuses()
                let account = result.account.isEmpty ? "" : "：\(result.account)"
                let presenter = presentingViewController
                dismiss(animated: true) {
                    if let presenter { ToastPresenter.show("\(self.mode.label) 已登录\(account)", in: presenter) }
                }
                return
            case "expired":
                finish(failed: result.message.isEmpty ? "二维码已过期" : result.message)
                return
            case "failed":
                finish(failed: result.message.isEmpty ? "登录失败" : result.message)
                return
            default:
                if !result.message.isEmpty { statusLabel.text = result.message }
            }
        }
    }

    private func finish(failed message: String) {
        spinner.stopAnimating()
        spinner.isHidden = true
        statusLabel.text = message
        refreshButton.isHidden = false
        imageView.alpha = 0.25
    }
}

// MARK: - In-app web login

/// The site's own login page in a visible WKWebView with a desktop Safari UA. Once a session
/// cookie appears (or changes) the site's cookies go to POST /api/v1/auth/{mode}/import.
@MainActor
final class WebLoginViewController: UIViewController, WKNavigationDelegate, WKHTTPCookieStoreObserver {
    private let mode: ModeID
    private let site: WebLoginSiteSpec
    private let store: AppStore
    private var webView: WKWebView!
    private let progressView = UIProgressView(progressViewStyle: .bar)
    private var progressObservation: NSKeyValueObservation?
    /// Session cookies already in the shared store when the page opened: a stale one must not count as a login.
    private var initialSessions: [String: String] = [:]
    private var importing = false

    init(mode: ModeID, site: WebLoginSiteSpec, store: AppStore) {
        self.mode = mode
        self.site = site
        self.store = store
        super.init(nibName: nil, bundle: nil)
    }

    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    override func viewDidLoad() {
        super.viewDidLoad()
        title = "\(mode.label) 网页登录"
        view.backgroundColor = Theme.canvas
        navigationItem.leftBarButtonItem = UIBarButtonItem(systemItem: .close, primaryAction: UIAction { [weak self] _ in
            self?.dismiss(animated: true)
        })
        navigationItem.rightBarButtonItem = UIBarButtonItem(title: "完成", primaryAction: UIAction { [weak self] _ in
            Task { await self?.importIfSignedIn(manual: true) }
        })

        let configuration = WKWebViewConfiguration()
        configuration.websiteDataStore = .default()
        webView = WKWebView(frame: .zero, configuration: configuration)
        webView.customUserAgent = NativeReverseBridge.desktopUserAgent
        webView.navigationDelegate = self
        webView.translatesAutoresizingMaskIntoConstraints = false
        view.addSubview(webView)
        progressView.translatesAutoresizingMaskIntoConstraints = false
        view.addSubview(progressView)
        NSLayoutConstraint.activate([
            progressView.topAnchor.constraint(equalTo: view.safeAreaLayoutGuide.topAnchor),
            progressView.leadingAnchor.constraint(equalTo: view.leadingAnchor),
            progressView.trailingAnchor.constraint(equalTo: view.trailingAnchor),
            webView.topAnchor.constraint(equalTo: view.safeAreaLayoutGuide.topAnchor),
            webView.leadingAnchor.constraint(equalTo: view.leadingAnchor),
            webView.trailingAnchor.constraint(equalTo: view.trailingAnchor),
            webView.bottomAnchor.constraint(equalTo: view.bottomAnchor),
        ])
        progressObservation = webView.observe(\.estimatedProgress) { [weak self] _, _ in
            Task { @MainActor in
                guard let self else { return }
                let progress = Float(self.webView.estimatedProgress)
                self.progressView.setProgress(progress, animated: true)
                self.progressView.isHidden = progress >= 1
            }
        }

        let cookieStore = configuration.websiteDataStore.httpCookieStore
        Task {
            initialSessions = sessionValues(await cookieStore.allCookies())
            cookieStore.add(self)
            webView.load(URLRequest(url: site.loginURL))
        }
    }

    override func viewDidDisappear(_ animated: Bool) {
        super.viewDidDisappear(animated)
        if isBeingDismissed || navigationController?.isBeingDismissed == true {
            webView.configuration.websiteDataStore.httpCookieStore.remove(self)
        }
    }

    nonisolated func cookiesDidChange(in cookieStore: WKHTTPCookieStore) {
        Task { @MainActor in await self.importIfSignedIn(manual: false) }
    }

    func webView(_ webView: WKWebView, didFinish navigation: WKNavigation!) {
        Task { await importIfSignedIn(manual: false) }
    }

    /// Keeps the page on the site (as Android's `allowsNavigation`); frames such as a captcha may load from anywhere.
    func webView(_ webView: WKWebView, decidePolicyFor navigationAction: WKNavigationAction) async -> WKNavigationActionPolicy {
        guard let url = navigationAction.request.url, let scheme = url.scheme?.lowercased() else { return .cancel }
        if scheme == "about" { return .allow }
        guard scheme == "https" else { return .cancel }
        let mainFrame = navigationAction.targetFrame?.isMainFrame ?? true
        return !mainFrame || site.owns(host: url.host ?? "") ? .allow : .cancel
    }

    private func sessionValues(_ cookies: [HTTPCookie]) -> [String: String] {
        var values: [String: String] = [:]
        for cookie in cookies where site.owns(host: WebLoginSite.normalized(cookie.domain)) && site.sessionCookies.contains(cookie.name) {
            values[cookie.name] = cookie.value
        }
        return values
    }

    private func importIfSignedIn(manual: Bool) async {
        guard !importing else { return }
        let all = await webView.configuration.websiteDataStore.httpCookieStore.allCookies()
        let sessions = sessionValues(all)
        let fresh = sessions.contains { initialSessions[$0.key] != $0.value }
        guard fresh || (manual && !sessions.isEmpty) else {
            if manual { ToastPresenter.show("还没有检测到登录，请先在页面里完成登录", in: self) }
            return
        }
        importing = true
        let cookies = all.filter { site.owns(host: WebLoginSite.normalized($0.domain)) }.map { cookie in
            CoreCookie(
                name: cookie.name, value: cookie.value, domain: cookie.domain, path: cookie.path,
                expires: Int64(cookie.expiresDate?.timeIntervalSince1970 ?? 0), secure: cookie.isSecure,
                httpOnly: cookie.isHTTPOnly,
                localWeb: mode == .douyin && cookie.name == "sessionid" ? true : nil
            )
        }
        do {
            let state = try await store.importCookies(cookies, for: mode)
            guard state.signedIn else {
                importing = false
                if manual { ToastPresenter.show("Cookie 已导入，但还未识别为登录状态", in: self) }
                return
            }
            let presenter = presentingViewController
            let account = state.account.isEmpty ? "" : "：\(state.account)"
            dismiss(animated: true) {
                if let presenter { ToastPresenter.show("\(self.mode.label) 已登录\(account)", in: presenter) }
            }
        } catch {
            importing = false
            ToastPresenter.show("导入登录失败：\(error.localizedDescription)", in: self)
        }
    }
}
