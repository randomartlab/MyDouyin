import CFNetwork
import Foundation
import UIKit
#if canImport(MyDouyinCore)
import MyDouyinCore
#endif

/// Where the Go core is.
enum CoreRuntimeState: Sendable, Equatable {
    case stopped
    case running(CoreEndpoint)
    /// MyDouyinCore.xcframework is not linked into this build.
    case unavailable
    case failed(String)

    var endpoint: CoreEndpoint? {
        if case .running(let endpoint) = self { return endpoint }
        return nil
    }
}

/// Starts, trims and stops the in-process Go core through its C ABI
/// (`MyDouyinCoreStart/Stop/Trim/FreeString`). An external endpoint (a core
/// started elsewhere, or a test server) skips the C calls.
actor CoreRuntime {
    static let shared = CoreRuntime()

    private let externalEndpoint: CoreEndpoint?
    private(set) var state: CoreRuntimeState = .stopped
    private var memoryWarningObserver: (any NSObjectProtocol)?
    private var healthTask: Task<CoreRuntimeState, Never>?
    private var resumeTask: Task<CoreRuntimeState, Never>?

    init(externalEndpoint: CoreEndpoint? = nil) {
        self.externalEndpoint = externalEndpoint
    }

    /// Starts the core once; later calls answer the running state.
    @discardableResult
    func start() async -> CoreRuntimeState {
        if case .running = state { return state }
        if let externalEndpoint {
            state = .running(externalEndpoint)
            await ImagePipeline.shared.configure(endpoint: externalEndpoint)
            return state
        }
        #if canImport(MyDouyinCore)
        do {
            let paths = try Self.directories()
            let config = await Self.startConfig()
            let configJSON = String(decoding: try CoreJSON.encoder().encode(config), as: UTF8.self)
            let raw = paths.data.withCString { data in
                paths.cache.withCString { cache in
                    configJSON.withCString { json in
                        MyDouyinCoreStart(data, cache, json)
                    }
                }
            }
            guard let raw else {
                state = .failed("内核没有返回启动信息")
                return state
            }
            let infoJSON = String(cString: raw)
            MyDouyinCoreFreeString(raw)
            let endpoint = try CoreJSON.decoder().decode(CoreEndpoint.self, from: Data(infoJSON.utf8))
            if !endpoint.error.isEmpty {
                state = .failed(endpoint.error)
            } else {
                state = .running(endpoint)
                await ImagePipeline.shared.configure(endpoint: endpoint)
                observeMemoryWarnings()
            }
        } catch {
            state = .failed(error.localizedDescription)
        }
        return state
        #else
        state = .unavailable
        return state
        #endif
    }

    func stop() async {
        if let memoryWarningObserver {
            NotificationCenter.default.removeObserver(memoryWarningObserver)
            self.memoryWarningObserver = nil
        }
        guard case .running = state else { return }
        #if canImport(MyDouyinCore)
        if externalEndpoint == nil {
            MyDouyinCoreStop()
        }
        #endif
        state = .stopped
        await ImagePipeline.shared.configure(endpoint: nil)
    }

    /// Asks the core to drop caches; `level` follows Android's onTrimMemory levels.
    func trim(level: Int) {
        guard case .running = state, externalEndpoint == nil else { return }
        #if canImport(MyDouyinCore)
        MyDouyinCoreTrim(Int32(clamping: level))
        #endif
    }

    /// Drops idle loopback and upstream sockets before iOS freezes the process.
    func suspend() {
        guard case .running = state, externalEndpoint == nil else { return }
        #if canImport(MyDouyinCore)
        MyDouyinCoreSuspend()
        #endif
    }

    /// Re-verifies and, if needed, rebinds the Go core's loopback listeners after suspension.
    @discardableResult
    func resume() async -> CoreRuntimeState {
        if let existing = resumeTask {
            return await existing.value
        }
        let task = Task { await self.performResume() }
        resumeTask = task
        let result = await task.value
        resumeTask = nil
        return result
    }

    /// Single-flight health probe: returns `.running` if `/api/v1/health` answers within 1.5s,
    /// otherwise resumes (or starts) the core.
    @discardableResult
    func ensureHealthy() async -> CoreRuntimeState {
        if let existing = healthTask {
            return await existing.value
        }
        let task = Task { await self.performEnsureHealthy() }
        healthTask = task
        let result = await task.value
        healthTask = nil
        return result
    }

    private func performResume() async -> CoreRuntimeState {
        if let externalEndpoint {
            state = .running(externalEndpoint)
            await ImagePipeline.shared.configure(endpoint: externalEndpoint)
            await ImagePipeline.shared.resetLoopbackSession()
            return state
        }
        #if canImport(MyDouyinCore)
        if case .stopped = state {
            let started = await start()
            await ImagePipeline.shared.resetLoopbackSession()
            return started
        }
        let infoJSON: String? = await withCheckedContinuation { continuation in
            DispatchQueue.global(qos: .userInitiated).async {
                guard let raw = MyDouyinCoreResume() else {
                    continuation.resume(returning: nil)
                    return
                }
                let text = String(cString: raw)
                MyDouyinCoreFreeString(raw)
                continuation.resume(returning: text)
            }
        }
        guard let infoJSON else {
            state = .failed("内核没有返回恢复信息")
            return state
        }
        do {
            let endpoint = try CoreJSON.decoder().decode(CoreEndpoint.self, from: Data(infoJSON.utf8))
            if !endpoint.error.isEmpty {
                if endpoint.error.lowercased().contains("not running") {
                    state = .stopped
                    let started = await start()
                    await ImagePipeline.shared.resetLoopbackSession()
                    return started
                }
                state = .failed(endpoint.error)
            } else {
                state = .running(endpoint)
                await ImagePipeline.shared.configure(endpoint: endpoint)
                await ImagePipeline.shared.resetLoopbackSession()
                observeMemoryWarnings()
            }
        } catch {
            state = .failed(error.localizedDescription)
        }
        return state
        #else
        state = .unavailable
        return state
        #endif
    }

    private func performEnsureHealthy() async -> CoreRuntimeState {
        switch state {
        case .running(let endpoint):
            if await Self.probeHealth(endpoint: endpoint) {
                return .running(endpoint)
            }
            return await resume()
        case .stopped:
            return await start()
        case .failed:
            return await resume()
        case .unavailable:
            return .unavailable
        }
    }

    private static func probeHealth(endpoint: CoreEndpoint) async -> Bool {
        let trimmed = endpoint.apiBaseUrl.hasSuffix("/") ? String(endpoint.apiBaseUrl.dropLast()) : endpoint.apiBaseUrl
        guard let base = URL(string: trimmed) else { return false }
        let healthURL = base.appending(path: "api/v1/health")
        var request = URLRequest(url: healthURL)
        request.httpMethod = "GET"
        request.timeoutInterval = 1.5
        request.cachePolicy = .reloadIgnoringLocalCacheData
        if !endpoint.token.isEmpty {
            request.setValue("Bearer \(endpoint.token)", forHTTPHeaderField: "Authorization")
        }
        let config = CoreClient.loopbackConfiguration(.ephemeral)
        config.timeoutIntervalForRequest = 1.5
        config.timeoutIntervalForResource = 1.5
        let session = URLSession(configuration: config)
        defer { session.finishTasksAndInvalidate() }
        do {
            let (_, response) = try await session.data(for: request)
            guard let http = response as? HTTPURLResponse else { return false }
            return (200..<300).contains(http.statusCode)
        } catch {
            return false
        }
    }

    private func observeMemoryWarnings() {
        guard memoryWarningObserver == nil else { return }
        memoryWarningObserver = NotificationCenter.default.addObserver(
            forName: UIApplication.didReceiveMemoryWarningNotification,
            object: nil,
            queue: nil
        ) { [weak self] _ in
            Task { await self?.trim(level: 15) }
        }
    }

    // MARK: - Start inputs

    /// Application Support (private to the user, 0700) and Caches/MyDouyinCore.
    private static func directories() throws -> (data: String, cache: String) {
        let fm = FileManager.default
        let support = try fm.url(for: .applicationSupportDirectory, in: .userDomainMask, appropriateFor: nil, create: true)
        try fm.setAttributes([.posixPermissions: 0o700], ofItemAtPath: support.path)
        let caches = try fm.url(for: .cachesDirectory, in: .userDomainMask, appropriateFor: nil, create: true)
            .appending(path: "MyDouyinCore", directoryHint: .isDirectory)
        try fm.createDirectory(at: caches, withIntermediateDirectories: true)
        return (support.path, caches.path)
    }

    private static let deviceIDKey = "MyDouyinCore.deviceId"

    private static func startConfig() async -> CoreStartConfig {
        let defaults = UserDefaults.standard
        let deviceID: String
        if let saved = defaults.string(forKey: deviceIDKey), !saved.isEmpty {
            deviceID = saved
        } else {
            deviceID = UUID().uuidString.lowercased()
            defaults.set(deviceID, forKey: deviceIDKey)
        }
        let deviceName = await MainActor.run { UIDevice.current.name }
        let version = Bundle.main.object(forInfoDictionaryKey: "CFBundleShortVersionString") as? String ?? ""
        return CoreStartConfig(
            deviceId: deviceID,
            deviceName: deviceName,
            appVersion: version + "-ios",
            systemProxy: currentSystemProxyURL(),
            enableRemoteWeb: false
        )
    }

    /// The system HTTP, HTTPS or SOCKS proxy as "http://host:port" / "socks5://host:port", or "" when absent.
    nonisolated static func currentSystemProxyURL() -> String {
        guard let settings = CFNetworkCopySystemProxySettings()?.takeRetainedValue() as? [String: Any] else {
            return ""
        }
        return proxyURL(fromSystemSettings: settings)
    }

    nonisolated static func proxyURL(fromSystemSettings settings: [String: Any]) -> String {
        if let direct = extractProxyURL(from: settings) {
            return direct
        }
        if let scoped = settings["__SCOPED__"] as? [String: [String: Any]] {
            let orderedKeys = scoped.keys.sorted { lhs, rhs in
                let lhsTunnel = lhs.hasPrefix("utun") || lhs.hasPrefix("ipsec") || lhs.hasPrefix("ppp")
                let rhsTunnel = rhs.hasPrefix("utun") || rhs.hasPrefix("ipsec") || rhs.hasPrefix("ppp")
                if lhsTunnel != rhsTunnel { return lhsTunnel }
                return lhs < rhs
            }
            for key in orderedKeys {
                if let entry = scoped[key], let url = extractProxyURL(from: entry) {
                    return url
                }
            }
        }
        return ""
    }

    /// Checks HTTP, HTTPS, and SOCKS system proxy entries (using raw string keys for HTTPS/SOCKS
    /// because their CFNetwork constant symbols are marked unavailable in the iOS SDK headers even
    /// though CFNetworkCopySystemProxySettings populates those exact dictionary keys at runtime).
    nonisolated private static func extractProxyURL(from settings: [String: Any]) -> String? {
        let candidates: [(enableKey: String, hostKey: String, portKey: String, scheme: String)] = [
            (kCFNetworkProxiesHTTPEnable as String, kCFNetworkProxiesHTTPProxy as String, kCFNetworkProxiesHTTPPort as String, "http"),
            ("HTTPSEnable", "HTTPSProxy", "HTTPSPort", "http"),
            ("SOCKSEnable", "SOCKSProxy", "SOCKSPort", "socks5"),
        ]
        for candidate in candidates {
            let enabled = (settings[candidate.enableKey] as? NSNumber)?.boolValue ?? false
            guard enabled, let rawHost = settings[candidate.hostKey] as? String else { continue }
            let host = rawHost.trimmingCharacters(in: .whitespacesAndNewlines)
            guard !host.isEmpty,
                  let port = (settings[candidate.portKey] as? NSNumber)?.intValue,
                  port > 0 else {
                continue
            }
            let bracketed = host.contains(":") && !host.hasPrefix("[") ? "[\(host)]" : host
            return "\(candidate.scheme)://\(bracketed):\(port)"
        }
        return nil
    }
}
