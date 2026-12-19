import AVFoundation
import Foundation
import UniformTypeIdentifiers

/// Proxies AVPlayer loopback (`127.0.0.1` / `[::1]` / `localhost`) media requests through a
/// dedicated `URLSession` with `connectionProxyDictionary = [:]`, so system proxies like
/// Shadowrocket / Clash / Surge cannot intercept local `mediaserverd` traffic.
///
/// Supports streaming byte-range progressive MP4/audio (without buffering whole files in RAM)
/// and HLS `.m3u8` playlists (rewriting embedded loopback segment/map/key URLs to the custom
/// scheme so every sub-request also bypasses the system proxy).
final class LoopbackAssetResourceLoader: NSObject, AVAssetResourceLoaderDelegate, @unchecked Sendable {

    static let scheme = "mydouyin-loopback"

    private final class PendingRequest {
        let loadingRequest: AVAssetResourceLoadingRequest
        let originalURL: URL
        let task: URLSessionDataTask
        let requestedOffset: Int64
        let requestedLength: Int64
        let requestsAllToEnd: Bool
        let isContentInfoOnly: Bool

        var isPlaylist: Bool
        var playlistData = Data()
        var receivedFromServerOffset: Int64 = 0
        var bytesDelivered: Int64 = 0
        var finished = false

        init(
            loadingRequest: AVAssetResourceLoadingRequest,
            originalURL: URL,
            task: URLSessionDataTask,
            isPlaylist: Bool,
            isContentInfoOnly: Bool,
            requestedOffset: Int64,
            requestedLength: Int64,
            requestsAllToEnd: Bool
        ) {
            self.loadingRequest = loadingRequest
            self.originalURL = originalURL
            self.task = task
            self.isPlaylist = isPlaylist
            self.isContentInfoOnly = isContentInfoOnly
            self.requestedOffset = requestedOffset
            self.requestedLength = requestedLength
            self.requestsAllToEnd = requestsAllToEnd
        }
    }

    /// Breaks the `URLSession` -> `delegate` strong reference cycle so dropping the loader
    /// releases and invalidates the session cleanly.
    private final class SessionDelegateProxy: NSObject, URLSessionDataDelegate, @unchecked Sendable {
        weak var owner: LoopbackAssetResourceLoader?

        func urlSession(
            _ session: URLSession,
            dataTask: URLSessionDataTask,
            didReceive response: URLResponse,
            completionHandler: @escaping (URLSession.ResponseDisposition) -> Void
        ) {
            guard let owner else {
                completionHandler(.cancel)
                return
            }
            owner.handleResponse(for: dataTask, response: response, completionHandler: completionHandler)
        }

        func urlSession(_ session: URLSession, dataTask: URLSessionDataTask, didReceive data: Data) {
            owner?.handleData(for: dataTask, data: data)
        }

        func urlSession(_ session: URLSession, task: URLSessionTask, didCompleteWithError error: (any Error)?) {
            owner?.handleComplete(for: task, error: error)
        }
    }

    /// Serial queue shared by `AVAssetResourceLoader` and `URLSession`'s delegate queue so all
    /// mutable state (`activeTasks`, `isInvalidated`) is touched serially without locks.
    let queue: DispatchQueue

    private let headers: [String: String]
    private let session: URLSession
    private let delegateProxy: SessionDelegateProxy
    private var activeTasks: [Int: PendingRequest] = [:]
    private var isInvalidated = false
    private var isHLSAsset = false

    init(headers: [String: String] = [:]) {
        self.headers = headers
        let serialQueue = DispatchQueue(label: "dev.margbug.mydouyin.loopback-loader", qos: .userInitiated)
        self.queue = serialQueue

        let proxy = SessionDelegateProxy()
        self.delegateProxy = proxy

        let opQueue = OperationQueue()
        opQueue.maxConcurrentOperationCount = 1
        opQueue.underlyingQueue = serialQueue

        let config = CoreClient.loopbackConfiguration(.ephemeral)
        config.timeoutIntervalForRequest = 30
        config.httpMaximumConnectionsPerHost = 6
        self.session = URLSession(configuration: config, delegate: proxy, delegateQueue: opQueue)

        super.init()
        proxy.owner = self
    }

    deinit {
        session.invalidateAndCancel()
    }

    /// Cancels all in-flight loopback requests and tears down the underlying `URLSession`.
    func invalidate() {
        queue.async { [weak self] in
            guard let self, !self.isInvalidated else { return }
            self.isInvalidated = true
            let pending = Array(self.activeTasks.values)
            self.activeTasks.removeAll()
            for entry in pending where !entry.finished {
                entry.finished = true
                entry.task.cancel()
            }
            self.session.invalidateAndCancel()
        }
    }

    // MARK: - Factory & URL Helpers

    /// Creates an `AVURLAsset`. When `forceProxyBypass` is true and `url` targets loopback,
    /// returns an asset routed through a new `LoopbackAssetResourceLoader` (caller MUST retain
    /// the returned loader for the `AVPlayerItem`'s lifetime).
    static func makeAsset(
        for url: URL,
        headers: [String: String],
        forceProxyBypass: Bool
    ) -> (AVURLAsset, LoopbackAssetResourceLoader?) {
        if forceProxyBypass, isLoopbackURL(url), let customURL = customSchemeURL(from: url) {
            let asset = AVURLAsset(url: customURL)
            let loader = LoopbackAssetResourceLoader(headers: headers)
            asset.resourceLoader.setDelegate(loader, queue: loader.queue)
            return (asset, loader)
        }
        var options: [String: Any] = [:]
        if !headers.isEmpty {
            options["AVURLAssetHTTPHeaderFieldsKey"] = headers
        }
        return (AVURLAsset(url: url, options: options), nil)
    }

    static func isLoopbackURL(_ url: URL) -> Bool {
        guard let scheme = url.scheme?.lowercased(),
              scheme == "http" || scheme == Self.scheme else {
            return false
        }
        switch url.host?.lowercased() {
        case "127.0.0.1", "localhost", "::1", "[::1]":
            return true
        default:
            return false
        }
    }

    static func customSchemeURL(from url: URL) -> URL? {
        guard var components = URLComponents(url: url, resolvingAgainstBaseURL: false) else { return nil }
        components.scheme = Self.scheme
        return components.url
    }

    static func originalLoopbackURL(from url: URL) -> URL? {
        guard url.scheme?.lowercased() == Self.scheme,
              var components = URLComponents(url: url, resolvingAgainstBaseURL: false) else {
            return nil
        }
        components.scheme = "http"
        return components.url
    }

    /// Rewrites loopback `http://127.0.0.1...`, `http://[::1]...`, and `http://localhost...`
    /// URLs inside an HLS `.m3u8` playlist to `mydouyin-loopback://...`.
    static func rewritePlaylist(_ body: String) -> String {
        guard !body.isEmpty else { return body }
        let pattern = #"(?i)http://(127\.0\.0\.1|\[::1\]|localhost)(?=[:/]|$)"#
        guard let regex = try? NSRegularExpression(pattern: pattern) else { return body }
        let range = NSRange(body.startIndex..., in: body)
        return regex.stringByReplacingMatches(in: body, range: range, withTemplate: "\(Self.scheme)://$1")
    }

    static func parseTotalLength(fromContentRange header: String?) -> Int64? {
        guard let header, let slash = header.lastIndex(of: "/") else { return nil }
        let suffix = header[header.index(after: slash)...].trimmingCharacters(in: .whitespaces)
        guard suffix != "*", let length = Int64(suffix), length >= 0 else { return nil }
        return length
    }

    private static func parseRangeStart(fromContentRange header: String?) -> Int64? {
        guard let header else { return nil }
        let trimmed = header.trimmingCharacters(in: .whitespaces)
        let prefix = "bytes "
        guard trimmed.lowercased().hasPrefix(prefix) else { return nil }
        let rest = trimmed.dropFirst(prefix.count)
        guard let dash = rest.firstIndex(of: "-") else { return nil }
        return Int64(rest[..<dash].trimmingCharacters(in: .whitespaces))
    }

    static func contentTypeUTI(mimeType: String?, url: URL) -> String {
        let cleanMime = mimeType?
            .lowercased()
            .split(separator: ";")
            .first
            .map { $0.trimmingCharacters(in: .whitespaces) }

        if let cleanMime, !cleanMime.isEmpty {
            switch cleanMime {
            case "application/vnd.apple.mpegurl", "application/x-mpegurl", "audio/mpegurl", "audio/x-mpegurl":
                return UTType.m3uPlaylist.identifier
            case "video/mp2t":
                return UTType.mpeg2TransportStream.identifier
            case "video/mp4":
                return UTType.mpeg4Movie.identifier
            case "audio/mp4", "audio/x-m4a":
                return UTType.mpeg4Audio.identifier
            case "audio/mpeg":
                return UTType.mp3.identifier
            default:
                if let ut = UTType(mimeType: cleanMime) {
                    return ut.identifier
                }
            }
        }

        let ext = url.pathExtension.lowercased()
        if !ext.isEmpty {
            switch ext {
            case "m3u8", "m3u":
                return UTType.m3uPlaylist.identifier
            case "ts":
                return UTType.mpeg2TransportStream.identifier
            case "m4s", "mp4":
                return UTType.mpeg4Movie.identifier
            case "m4a", "aac":
                return UTType.mpeg4Audio.identifier
            case "mp3":
                return UTType.mp3.identifier
            default:
                if let ut = UTType(filenameExtension: ext) {
                    return ut.identifier
                }
            }
        }
        return UTType.mpeg4Movie.identifier
    }

    /// Apple's HLS loader (`FigHLS`) rejects custom-scheme data responses for media and init
    /// segments with `CoreMediaErrorDomain -12881 (custom url not redirect)`. Playlists (`.m3u8` /
    /// `.m3u`) and encryption keys are served directly via `URLSession`, while HLS media segments
    /// redirect cleanly to their loopback `http://` URL.
    static func shouldRedirectHLSSegment(isHLSAsset: Bool, url: URL) -> Bool {
        guard isHLSAsset else { return false }
        let ext = url.pathExtension.lowercased()
        if ext == "m3u8" || ext == "m3u" || ext == "key" {
            return false
        }
        return true
    }

    // MARK: - AVAssetResourceLoaderDelegate

    func resourceLoader(
        _ resourceLoader: AVAssetResourceLoader,
        shouldWaitForLoadingOfRequestedResource loadingRequest: AVAssetResourceLoadingRequest
    ) -> Bool {
        guard !isInvalidated,
              let requestURL = loadingRequest.request.url,
              let originalURL = Self.originalLoopbackURL(from: requestURL) else {
            return false
        }

        let ext = originalURL.pathExtension.lowercased()
        let isPlaylistHint = ext == "m3u8" || ext == "m3u"
        if isPlaylistHint {
            isHLSAsset = true
        }
        if Self.shouldRedirectHLSSegment(isHLSAsset: isHLSAsset, url: originalURL) {
            var redirectRequest = URLRequest(url: originalURL)
            redirectRequest.cachePolicy = .reloadIgnoringLocalCacheData
            for (key, value) in headers {
                let lower = key.lowercased()
                guard lower != "range" && lower != "host" else { continue }
                redirectRequest.setValue(value, forHTTPHeaderField: key)
            }
            loadingRequest.redirect = redirectRequest
            loadingRequest.response = HTTPURLResponse(
                url: originalURL,
                statusCode: 302,
                httpVersion: nil,
                headerFields: nil
            )
            loadingRequest.finishLoading()
            return true
        }
        let dataRequest = loadingRequest.dataRequest
        let contentInfo = loadingRequest.contentInformationRequest
        let isContentInfoOnly = (dataRequest == nil && contentInfo != nil)

        var urlRequest = URLRequest(url: originalURL)
        urlRequest.httpMethod = "GET"
        urlRequest.cachePolicy = .reloadIgnoringLocalCacheData
        for (key, value) in headers {
            let lower = key.lowercased()
            guard lower != "range" && lower != "host" else { continue }
            urlRequest.setValue(value, forHTTPHeaderField: key)
        }

        let requestedOffset: Int64
        let requestedLength: Int64
        let requestsAllToEnd: Bool

        if let dataRequest {
            let current = dataRequest.currentOffset
            requestedOffset = max(0, current > dataRequest.requestedOffset ? current : dataRequest.requestedOffset)
            requestedLength = Int64(max(0, dataRequest.requestedLength))
            requestsAllToEnd = dataRequest.requestsAllDataToEndOfResource
        } else {
            requestedOffset = 0
            requestedLength = 0
            requestsAllToEnd = true
        }

        if !isPlaylistHint {
            if isContentInfoOnly {
                urlRequest.setValue("bytes=0-1", forHTTPHeaderField: "Range")
            } else if dataRequest != nil {
                if requestsAllToEnd {
                    if requestedOffset > 0 {
                        urlRequest.setValue("bytes=\(requestedOffset)-", forHTTPHeaderField: "Range")
                    } else if contentInfo != nil {
                        urlRequest.setValue("bytes=0-", forHTTPHeaderField: "Range")
                    }
                } else if requestedLength > 0 {
                    let end = requestedOffset + requestedLength - 1
                    urlRequest.setValue("bytes=\(requestedOffset)-\(end)", forHTTPHeaderField: "Range")
                }
            }
        }

        let task = session.dataTask(with: urlRequest)
        let entry = PendingRequest(
            loadingRequest: loadingRequest,
            originalURL: originalURL,
            task: task,
            isPlaylist: isPlaylistHint,
            isContentInfoOnly: isContentInfoOnly,
            requestedOffset: requestedOffset,
            requestedLength: requestedLength,
            requestsAllToEnd: requestsAllToEnd
        )
        activeTasks[task.taskIdentifier] = entry
        task.resume()
        return true
    }

    func resourceLoader(
        _ resourceLoader: AVAssetResourceLoader,
        didCancel loadingRequest: AVAssetResourceLoadingRequest
    ) {
        guard let pair = activeTasks.first(where: { $0.value.loadingRequest === loadingRequest }) else { return }
        activeTasks.removeValue(forKey: pair.key)
        pair.value.finished = true
        pair.value.task.cancel()
    }

    // MARK: - URLSessionDataDelegate Handlers (run on `queue`)

    private func handleResponse(
        for dataTask: URLSessionDataTask,
        response: URLResponse,
        completionHandler: @escaping (URLSession.ResponseDisposition) -> Void
    ) {
        guard let entry = activeTasks[dataTask.taskIdentifier],
              !entry.finished,
              !entry.loadingRequest.isCancelled else {
            completionHandler(.cancel)
            return
        }

        guard let http = response as? HTTPURLResponse else {
            completionHandler(.allow)
            return
        }

        guard (200..<300).contains(http.statusCode) else {
            entry.finished = true
            activeTasks.removeValue(forKey: dataTask.taskIdentifier)
            completionHandler(.cancel)
            let error = NSError(
                domain: NSURLErrorDomain,
                code: NSURLErrorBadServerResponse,
                userInfo: [NSLocalizedDescriptionKey: "HTTP \(http.statusCode)"]
            )
            entry.loadingRequest.finishLoading(with: error)
            return
        }

        let mime = (http.mimeType ?? "").lowercased()
        if mime.contains("mpegurl") || mime == "application/vnd.apple.mpegurl" || mime == "audio/mpegurl" || mime == "audio/x-mpegurl" {
            entry.isPlaylist = true
            isHLSAsset = true
        }

        if entry.isPlaylist {
            completionHandler(.allow)
            return
        }

        let contentRange = http.value(forHTTPHeaderField: "Content-Range")
        let acceptRanges = http.value(forHTTPHeaderField: "Accept-Ranges")?.lowercased() ?? ""
        let isPartial = http.statusCode == 206
        let totalLength = Self.parseTotalLength(fromContentRange: contentRange)
            ?? (http.expectedContentLength > 0 ? http.expectedContentLength : 0)
        let supportsRanges = isPartial || acceptRanges.contains("bytes")

        if let info = entry.loadingRequest.contentInformationRequest {
            info.contentType = Self.contentTypeUTI(mimeType: http.mimeType, url: entry.originalURL)
            if totalLength > 0 {
                info.contentLength = totalLength
            }
            info.isByteRangeAccessSupported = supportsRanges
        }

        if isPartial {
            entry.receivedFromServerOffset = Self.parseRangeStart(fromContentRange: contentRange) ?? entry.requestedOffset
        } else {
            entry.receivedFromServerOffset = 0
        }

        if entry.isContentInfoOnly {
            entry.finished = true
            activeTasks.removeValue(forKey: dataTask.taskIdentifier)
            completionHandler(.cancel)
            entry.loadingRequest.finishLoading()
            return
        }

        completionHandler(.allow)
    }

    private func handleData(for dataTask: URLSessionDataTask, data: Data) {
        guard let entry = activeTasks[dataTask.taskIdentifier],
              !entry.finished,
              !entry.loadingRequest.isCancelled else {
            dataTask.cancel()
            return
        }

        if entry.isPlaylist {
            entry.playlistData.append(data)
            return
        }

        guard let dataRequest = entry.loadingRequest.dataRequest else { return }

        let chunkStart = entry.receivedFromServerOffset
        let chunkEnd = chunkStart + Int64(data.count)
        entry.receivedFromServerOffset = chunkEnd

        let needStart = entry.requestedOffset + entry.bytesDelivered
        if chunkEnd <= needStart {
            return
        }

        let sliceStart = Int(max(0, needStart - chunkStart))
        var sliceEnd = data.count

        if !entry.requestsAllToEnd, entry.requestedLength > 0 {
            let remaining = entry.requestedLength - entry.bytesDelivered
            if remaining <= 0 {
                entry.finished = true
                activeTasks.removeValue(forKey: dataTask.taskIdentifier)
                dataTask.cancel()
                entry.loadingRequest.finishLoading()
                return
            }
            sliceEnd = min(sliceEnd, sliceStart + Int(remaining))
        }

        if sliceEnd > sliceStart {
            let slice = (sliceStart == 0 && sliceEnd == data.count) ? data : data.subdata(in: sliceStart..<sliceEnd)
            dataRequest.respond(with: slice)
            entry.bytesDelivered += Int64(slice.count)
        }

        if !entry.requestsAllToEnd, entry.requestedLength > 0, entry.bytesDelivered >= entry.requestedLength {
            entry.finished = true
            activeTasks.removeValue(forKey: dataTask.taskIdentifier)
            dataTask.cancel()
            entry.loadingRequest.finishLoading()
        }
    }

    private func handleComplete(for task: URLSessionTask, error: (any Error)?) {
        guard let entry = activeTasks.removeValue(forKey: task.taskIdentifier) else { return }
        guard !entry.finished, !entry.loadingRequest.isCancelled, !entry.loadingRequest.isFinished else { return }
        entry.finished = true

        if let error {
            let ns = error as NSError
            if ns.domain == NSURLErrorDomain && ns.code == NSURLErrorCancelled {
                return
            }
            entry.loadingRequest.finishLoading(with: error)
            return
        }

        if entry.isPlaylist {
            let text = String(decoding: entry.playlistData, as: UTF8.self)
            let rewritten = Self.rewritePlaylist(text)
            let rewrittenData = Data(rewritten.utf8)

            if let info = entry.loadingRequest.contentInformationRequest {
                info.contentType = UTType.m3uPlaylist.identifier
                info.contentLength = Int64(rewrittenData.count)
                info.isByteRangeAccessSupported = false
            }

            if let dataRequest = entry.loadingRequest.dataRequest {
                let offset = Int(max(0, dataRequest.requestedOffset))
                if offset < rewrittenData.count {
                    let end: Int
                    if dataRequest.requestsAllDataToEndOfResource || dataRequest.requestedLength <= 0 {
                        end = rewrittenData.count
                    } else {
                        end = min(rewrittenData.count, offset + dataRequest.requestedLength)
                    }
                    let slice = (offset == 0 && end == rewrittenData.count)
                        ? rewrittenData
                        : rewrittenData.subdata(in: offset..<end)
                    dataRequest.respond(with: slice)
                }
            }
            entry.loadingRequest.finishLoading()
            return
        }

        entry.loadingRequest.finishLoading()
    }
}
