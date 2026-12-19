import AVFoundation
import CoreImage
import PhotosUI
import UIKit

// MARK: - Pairing QR payload

/// What a desktop's pairing QR carries. A bare code has no host: the caller picks the peer.
struct CompanionPairQRPayload: Equatable, Sendable {
    let host: String
    let port: Int
    let code: String
    var name: String = ""

    var isCodeOnly: Bool { host.isEmpty }
}

/// Reads the pairing QR's text in any of the forms a desktop or a screenshot may show:
/// `mydouyin://pair?host=&port=&code=&name=`, an http(s) URL with those query items (or its own
/// host and port), a JSON object, `host:port/code`, `host:port?code=`, `host:port#code`
/// (IPv4, a hostname or `[ipv6]`), or the bare 6-digit code. The port defaults to 43220.
enum CompanionPairQRParser {
    static let defaultPort = 43220

    static func parse(_ raw: String) -> CompanionPairQRPayload? {
        let text = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !text.isEmpty else { return nil }
        if isCode(text) {
            return CompanionPairQRPayload(host: "", port: defaultPort, code: text)
        }
        if text.hasPrefix("{") {
            return parseJSON(text)
        }
        if text.contains("://") {
            return parseURL(text)
        }
        return parseCompact(text)
    }

    static func isCode(_ text: String) -> Bool {
        text.count == 6 && text.allSatisfy { $0.isASCII && $0.isNumber }
    }

    private static func payload(host: String?, port: Int?, code: String?, name: String? = nil) -> CompanionPairQRPayload? {
        let host = (host ?? "").trimmingCharacters(in: CharacterSet(charactersIn: "[] "))
        let port = port ?? defaultPort
        guard let code, isCode(code), (1...65_535).contains(port) else { return nil }
        guard host.isEmpty || isHost(host) else { return nil }
        return CompanionPairQRPayload(host: host, port: port, code: code, name: name ?? "")
    }

    /// An IPv4 address or hostname (letters, digits, `.`, `-`), or an IPv6 address (hex digits and `:`).
    private static func isHost(_ host: String) -> Bool {
        if host.contains(":") {
            return host.allSatisfy { $0.isHexDigit || $0 == ":" || $0 == "." }
        }
        return host.allSatisfy { ($0.isASCII && ($0.isLetter || $0.isNumber)) || $0 == "." || $0 == "-" }
    }

    private static func parseJSON(_ text: String) -> CompanionPairQRPayload? {
        guard let object = try? CoreJSON.decoder().decode([String: JSONValue].self, from: Data(text.utf8)) else { return nil }
        func string(_ key: String) -> String? {
            switch object[key] {
            case .string(let value)?: return value
            case .int(let value)?: return String(value)
            default: return nil
            }
        }
        guard let host = string("host"), !host.isEmpty else { return nil }
        return payload(host: host, port: object["port"]?.intValue, code: string("code"), name: string("name"))
    }

    private static func parseURL(_ text: String) -> CompanionPairQRPayload? {
        guard let components = URLComponents(string: text), let scheme = components.scheme?.lowercased() else { return nil }
        let query = Dictionary(
            (components.queryItems ?? []).compactMap { item in item.value.map { (item.name, $0) } },
            uniquingKeysWith: { first, _ in first }
        )
        let code = query["code"] ?? components.fragment
        switch scheme {
        case "mydouyin":
            guard let host = query["host"], !host.isEmpty else { return nil }
            return payload(host: host, port: query["port"].flatMap(Int.init), code: code, name: query["name"])
        case "http", "https":
            let host = query["host"] ?? components.host
            guard let host, !host.isEmpty else { return nil }
            return payload(host: host, port: query["port"].flatMap(Int.init) ?? components.port, code: code, name: query["name"])
        default:
            return nil
        }
    }

    /// `host[:port]` followed by `/code`, `#code` or `?code=…`.
    private static func parseCompact(_ text: String) -> CompanionPairQRPayload? {
        var rest = Substring(text)
        let host: Substring
        if rest.hasPrefix("[") {
            guard let close = rest.firstIndex(of: "]") else { return nil }
            host = rest[rest.index(after: rest.startIndex)..<close]
            rest = rest[rest.index(after: close)...]
        } else {
            let end = rest.firstIndex { ":/?#".contains($0) } ?? rest.endIndex
            host = rest[..<end]
            rest = rest[end...]
        }
        var port: Int?
        if rest.hasPrefix(":") {
            let digits = rest.dropFirst().prefix { $0.isASCII && $0.isNumber }
            guard let value = Int(digits) else { return nil }
            port = value
            rest = rest.dropFirst(1 + digits.count)
        }
        let code: String?
        if rest.hasPrefix("/") || rest.hasPrefix("#") {
            code = String(rest.dropFirst()).trimmingCharacters(in: CharacterSet(charactersIn: "/"))
        } else if rest.hasPrefix("?") {
            code = URLComponents(string: "x://h" + rest)?.queryItems?.first { $0.name == "code" }?.value
        } else {
            return nil
        }
        guard !host.isEmpty else { return nil }
        return payload(host: String(host), port: port, code: code)
    }
}

// MARK: - Scanner

/// Scans the desktop's pairing QR with the camera, from a photo or screenshot (the only way on a
/// Mac or a simulator without a camera), or hands over to manual entry.
@MainActor
final class CompanionQRScannerViewController: UIViewController {

    private let onScan: (CompanionPairQRPayload) -> Void
    private let onManualEntry: () -> Void

    /// The capture session lives on its own queue: `startRunning` blocks.
    private final class Capture: @unchecked Sendable {
        let session = AVCaptureSession()
        let queue = DispatchQueue(label: "MyDouyin.QRScanner")
    }

    private let capture = Capture()
    private var device: AVCaptureDevice?
    private var previewLayer: AVCaptureVideoPreviewLayer?
    private var rotation: AVCaptureDevice.RotationCoordinator?
    private var finished = false
    private var lastRejected = ""

    private let dimLayer = CAShapeLayer()
    private let reticle = UIView()
    private let hintLabel = UILabel()
    private let statusStack = UIStackView()
    private let statusLabel = UILabel()
    private let settingsButton = UIButton(type: .system)
    private let torchButton = UIButton(type: .system)

    private static let reticleSize: CGFloat = 240

    init(onScan: @escaping (CompanionPairQRPayload) -> Void, onManualEntry: @escaping () -> Void) {
        self.onScan = onScan
        self.onManualEntry = onManualEntry
        super.init(nibName: nil, bundle: nil)
        modalPresentationStyle = .fullScreen
    }

    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    override var preferredStatusBarStyle: UIStatusBarStyle { .lightContent }

    override func viewDidLoad() {
        super.viewDidLoad()
        view.backgroundColor = .black
        overrideUserInterfaceStyle = .dark
        setupOverlay()
        startCameraIfAllowed()
    }

    override func viewDidLayoutSubviews() {
        super.viewDidLayoutSubviews()
        previewLayer?.frame = view.bounds
        if let rotation, let connection = previewLayer?.connection {
            let angle = rotation.videoRotationAngleForHorizonLevelPreview
            if connection.isVideoRotationAngleSupported(angle) { connection.videoRotationAngle = angle }
        }
        let path = UIBezierPath(rect: view.bounds)
        path.append(UIBezierPath(roundedRect: reticle.frame, cornerRadius: 20))
        dimLayer.frame = view.bounds
        dimLayer.path = path.cgPath
    }

    override func viewWillDisappear(_ animated: Bool) {
        super.viewWillDisappear(animated)
        stopCamera()
    }

    // MARK: - Layout

    private func setupOverlay() {
        dimLayer.fillRule = .evenOdd
        dimLayer.fillColor = UIColor.black.withAlphaComponent(0.55).cgColor
        view.layer.addSublayer(dimLayer)

        reticle.layer.borderColor = UIColor.white.cgColor
        reticle.layer.borderWidth = 2
        reticle.layer.cornerRadius = 20
        reticle.translatesAutoresizingMaskIntoConstraints = false
        view.addSubview(reticle)

        hintLabel.text = "将电脑上「客厅伴侣」的配对二维码放入框内"
        hintLabel.font = .systemFont(ofSize: 15, weight: .medium)
        hintLabel.textColor = .white
        hintLabel.textAlignment = .center
        hintLabel.numberOfLines = 0
        hintLabel.translatesAutoresizingMaskIntoConstraints = false
        view.addSubview(hintLabel)

        statusLabel.font = .systemFont(ofSize: 15, weight: .medium)
        statusLabel.textColor = .white
        statusLabel.textAlignment = .center
        statusLabel.numberOfLines = 0
        var settingsConfig = UIButton.Configuration.filled()
        settingsConfig.cornerStyle = .capsule
        settingsConfig.title = "打开系统设置"
        settingsButton.configuration = settingsConfig
        settingsButton.addAction(UIAction { _ in
            guard let url = URL(string: UIApplication.openSettingsURLString) else { return }
            UIApplication.shared.open(url)
        }, for: .touchUpInside)
        statusStack.axis = .vertical
        statusStack.alignment = .center
        statusStack.spacing = 14
        statusStack.addArrangedSubview(statusLabel)
        statusStack.addArrangedSubview(settingsButton)
        statusStack.isHidden = true
        statusStack.translatesAutoresizingMaskIntoConstraints = false
        view.addSubview(statusStack)

        var closeConfig = UIButton.Configuration.plain()
        closeConfig.image = UIImage(systemName: "xmark", withConfiguration: UIImage.SymbolConfiguration(pointSize: 17, weight: .semibold))
        closeConfig.baseForegroundColor = .white
        let closeButton = UIButton(configuration: closeConfig)
        closeButton.accessibilityLabel = "关闭"
        closeButton.addAction(UIAction { [weak self] _ in self?.dismiss(animated: true) }, for: .touchUpInside)
        closeButton.translatesAutoresizingMaskIntoConstraints = false
        view.addSubview(closeButton)

        let titleLabel = UILabel()
        titleLabel.text = "扫码配对"
        titleLabel.font = .systemFont(ofSize: 17, weight: .semibold)
        titleLabel.textColor = .white
        titleLabel.translatesAutoresizingMaskIntoConstraints = false
        view.addSubview(titleLabel)

        torchButton.configuration = Self.actionConfig(symbol: "flashlight.off.fill", title: "手电筒")
        torchButton.addAction(UIAction { [weak self] _ in self?.toggleTorch() }, for: .touchUpInside)
        torchButton.isHidden = true
        let photoButton = UIButton(configuration: Self.actionConfig(symbol: "photo.on.rectangle", title: "从相册选择二维码"))
        photoButton.addAction(UIAction { [weak self] _ in self?.presentPhotoPicker() }, for: .touchUpInside)
        let manualButton = UIButton(configuration: Self.actionConfig(symbol: "keyboard", title: "手动输入"))
        manualButton.addAction(UIAction { [weak self] _ in self?.finishWithManualEntry() }, for: .touchUpInside)

        let actions = UIStackView(arrangedSubviews: [torchButton, photoButton, manualButton])
        actions.axis = .vertical
        actions.spacing = 10
        actions.alignment = .fill
        actions.translatesAutoresizingMaskIntoConstraints = false
        view.addSubview(actions)

        let guide = view.safeAreaLayoutGuide
        let centered = reticle.centerYAnchor.constraint(equalTo: guide.centerYAnchor, constant: -60)
        centered.priority = .defaultHigh
        NSLayoutConstraint.activate([
            closeButton.topAnchor.constraint(equalTo: guide.topAnchor, constant: 6),
            closeButton.leadingAnchor.constraint(equalTo: guide.leadingAnchor, constant: 8),
            closeButton.widthAnchor.constraint(equalToConstant: 44),
            closeButton.heightAnchor.constraint(equalToConstant: 44),
            titleLabel.centerXAnchor.constraint(equalTo: view.centerXAnchor),
            titleLabel.centerYAnchor.constraint(equalTo: closeButton.centerYAnchor),

            reticle.centerXAnchor.constraint(equalTo: view.centerXAnchor),
            centered,
            reticle.topAnchor.constraint(greaterThanOrEqualTo: closeButton.bottomAnchor, constant: 24),
            reticle.widthAnchor.constraint(equalToConstant: Self.reticleSize),
            reticle.heightAnchor.constraint(equalToConstant: Self.reticleSize),

            hintLabel.topAnchor.constraint(equalTo: reticle.bottomAnchor, constant: 20),
            hintLabel.leadingAnchor.constraint(equalTo: guide.leadingAnchor, constant: 32),
            hintLabel.trailingAnchor.constraint(equalTo: guide.trailingAnchor, constant: -32),

            statusStack.centerXAnchor.constraint(equalTo: reticle.centerXAnchor),
            statusStack.centerYAnchor.constraint(equalTo: reticle.centerYAnchor),
            statusStack.leadingAnchor.constraint(greaterThanOrEqualTo: guide.leadingAnchor, constant: 32),
            statusStack.trailingAnchor.constraint(lessThanOrEqualTo: guide.trailingAnchor, constant: -32),

            actions.topAnchor.constraint(greaterThanOrEqualTo: hintLabel.bottomAnchor, constant: 20),
            actions.centerXAnchor.constraint(equalTo: view.centerXAnchor),
            actions.widthAnchor.constraint(equalToConstant: 260),
            actions.bottomAnchor.constraint(equalTo: guide.bottomAnchor, constant: -20),
        ])
    }

    private static func actionConfig(symbol: String, title: String) -> UIButton.Configuration {
        var config = UIButton.Configuration.filled()
        config.cornerStyle = .capsule
        config.baseBackgroundColor = UIColor.white.withAlphaComponent(0.16)
        config.baseForegroundColor = .white
        config.image = UIImage(systemName: symbol, withConfiguration: UIImage.SymbolConfiguration(pointSize: 14, weight: .semibold))
        config.imagePadding = 8
        config.title = title
        config.contentInsets = NSDirectionalEdgeInsets(top: 12, leading: 16, bottom: 12, trailing: 16)
        return config
    }

    /// No camera (a simulator, most Macs without one) or no permission: the reticle area says why,
    /// and the photo and manual buttons stay as the way forward.
    private func showStatus(_ message: String, offersSettings: Bool) {
        reticle.isHidden = true
        hintLabel.isHidden = true
        dimLayer.isHidden = true
        statusLabel.text = message
        settingsButton.isHidden = !offersSettings
        statusStack.isHidden = false
    }

    // MARK: - Camera

    private func startCameraIfAllowed() {
        guard AVCaptureDevice.default(for: .video) != nil else {
            showStatus("这台设备没有可用的相机\n可以从相册选择二维码截图，或手动输入配对码", offersSettings: false)
            return
        }
        switch AVCaptureDevice.authorizationStatus(for: .video) {
        case .authorized:
            startCamera()
        case .notDetermined:
            AVCaptureDevice.requestAccess(for: .video) { [weak self] granted in
                Task { @MainActor in
                    guard let self else { return }
                    if granted {
                        self.startCamera()
                    } else {
                        self.showStatus("没有相机权限，无法扫码\n可以从相册选择二维码截图，或手动输入配对码", offersSettings: true)
                    }
                }
            }
        case .denied, .restricted:
            showStatus("没有相机权限，无法扫码\n请在系统设置里允许 MyDouyin 使用相机，或从相册选择、手动输入", offersSettings: true)
        @unknown default:
            showStatus("相机不可用\n可以从相册选择二维码截图，或手动输入配对码", offersSettings: false)
        }
    }

    private func startCamera() {
        guard let device = AVCaptureDevice.default(for: .video),
              let input = try? AVCaptureDeviceInput(device: device) else {
            showStatus("相机打开失败\n可以从相册选择二维码截图，或手动输入配对码", offersSettings: false)
            return
        }
        let session = capture.session
        let output = AVCaptureMetadataOutput()
        session.beginConfiguration()
        guard session.canAddInput(input), session.canAddOutput(output) else {
            session.commitConfiguration()
            showStatus("相机打开失败\n可以从相册选择二维码截图，或手动输入配对码", offersSettings: false)
            return
        }
        session.addInput(input)
        session.addOutput(output)
        output.setMetadataObjectsDelegate(self, queue: .main)
        if output.availableMetadataObjectTypes.contains(.qr) {
            output.metadataObjectTypes = [.qr]
        }
        session.commitConfiguration()

        let preview = AVCaptureVideoPreviewLayer(session: session)
        preview.videoGravity = .resizeAspectFill
        preview.frame = view.bounds
        view.layer.insertSublayer(preview, at: 0)
        previewLayer = preview
        rotation = AVCaptureDevice.RotationCoordinator(device: device, previewLayer: preview)
        self.device = device
        torchButton.isHidden = !Self.hasTorch(device)
        view.setNeedsLayout()

        let capture = capture
        capture.queue.async { capture.session.startRunning() }
    }

    private func stopCamera() {
        let capture = capture
        capture.queue.async {
            if capture.session.isRunning { capture.session.stopRunning() }
        }
    }

    private static func hasTorch(_ device: AVCaptureDevice) -> Bool {
        #if targetEnvironment(macCatalyst)
        return false
        #else
        return device.hasTorch && device.isTorchAvailable
        #endif
    }

    private func toggleTorch() {
        #if !targetEnvironment(macCatalyst)
        guard let device, Self.hasTorch(device), (try? device.lockForConfiguration()) != nil else { return }
        let on = device.torchMode != .on
        device.torchMode = on ? .on : .off
        device.unlockForConfiguration()
        torchButton.configuration = Self.actionConfig(symbol: on ? "flashlight.on.fill" : "flashlight.off.fill", title: on ? "关闭手电筒" : "手电筒")
        #endif
    }

    // MARK: - Results

    /// The first text that is a pairing QR ends the scan; anything else is said once and scanning goes on.
    private func handle(_ messages: [String]) {
        guard !finished else { return }
        if let payload = messages.lazy.compactMap(CompanionPairQRParser.parse).first {
            finished = true
            UINotificationFeedbackGenerator().notificationOccurred(.success)
            stopCamera()
            let onScan = onScan
            dismiss(animated: true) { onScan(payload) }
            return
        }
        guard let first = messages.first, first != lastRejected else { return }
        lastRejected = first
        ToastPresenter.show("这不是 MyDouyin 的配对二维码", in: self)
    }

    private func finishWithManualEntry() {
        finished = true
        stopCamera()
        let onManualEntry = onManualEntry
        dismiss(animated: true) { onManualEntry() }
    }

    // MARK: - Photo library

    private func presentPhotoPicker() {
        var config = PHPickerConfiguration()
        config.filter = .images
        config.selectionLimit = 1
        let picker = PHPickerViewController(configuration: config)
        picker.delegate = self
        present(picker, animated: true)
    }

    /// The QR codes CoreImage finds in a picture.
    nonisolated static func qrMessages(in image: UIImage) -> [String] {
        guard let ciImage = CIImage(image: image),
              let detector = CIDetector(ofType: CIDetectorTypeQRCode, context: nil, options: [CIDetectorAccuracy: CIDetectorAccuracyHigh])
        else { return [] }
        return detector.features(in: ciImage).compactMap { ($0 as? CIQRCodeFeature)?.messageString }
    }
}

extension CompanionQRScannerViewController: AVCaptureMetadataOutputObjectsDelegate {
    nonisolated func metadataOutput(_ output: AVCaptureMetadataOutput, didOutput metadataObjects: [AVMetadataObject], from connection: AVCaptureConnection) {
        let messages = metadataObjects.compactMap { ($0 as? AVMetadataMachineReadableCodeObject)?.stringValue }
        guard !messages.isEmpty else { return }
        MainActor.assumeIsolated { handle(messages) }
    }
}

extension CompanionQRScannerViewController: PHPickerViewControllerDelegate {
    func picker(_ picker: PHPickerViewController, didFinishPicking results: [PHPickerResult]) {
        picker.dismiss(animated: true)
        guard let provider = results.first?.itemProvider, provider.canLoadObject(ofClass: UIImage.self) else { return }
        provider.loadObject(ofClass: UIImage.self) { [weak self] object, _ in
            let messages = (object as? UIImage).map(Self.qrMessages(in:)) ?? []
            Task { @MainActor in
                guard let self else { return }
                if messages.isEmpty {
                    ToastPresenter.show("这张图片里没有识别到二维码", in: self)
                } else {
                    self.lastRejected = ""
                    self.handle(messages)
                }
            }
        }
    }
}
