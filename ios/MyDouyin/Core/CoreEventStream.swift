import Foundation
import os

/// Reconnect delay after `attempt` failures: 1 s, 2 s, 4 s, 8 s, then 15 s (as the Android client).
enum CoreBackoff {
    static func delay(attempt: Int) -> Duration {
        .milliseconds(min(1_000 << min(max(attempt, 0), 4), 15_000))
    }
}

/// Thread-safe trigger that lets foreground resume break a `CoreSocketLoop` out of
/// its backoff sleep or a stale WebSocket immediately.
final class CoreSocketWakeup: Sendable {
    private struct State {
        var generation: UInt64 = 0
        var sleepTask: Task<Void, Never>?
        var activeSocket: URLSessionWebSocketTask?
    }

    private let state = OSAllocatedUnfairLock(initialState: State())

    var currentGeneration: UInt64 {
        state.withLock { $0.generation }
    }

    func reconnectNow() {
        let (sleepTask, socket) = state.withLock { s -> (Task<Void, Never>?, URLSessionWebSocketTask?) in
            s.generation &+= 1
            let sleep = s.sleepTask
            s.sleepTask = nil
            let sock = s.activeSocket
            s.activeSocket = nil
            return (sleep, sock)
        }
        sleepTask?.cancel()
        socket?.cancel(with: .goingAway, reason: nil)
    }

    func attachSocket(_ socket: URLSessionWebSocketTask, for generation: UInt64) {
        let stale = state.withLock { s -> Bool in
            if s.generation != generation { return true }
            s.activeSocket = socket
            return false
        }
        if stale {
            socket.cancel(with: .goingAway, reason: nil)
        }
    }

    func detachSocket(_ socket: URLSessionWebSocketTask) {
        state.withLock { s in
            if s.activeSocket === socket {
                s.activeSocket = nil
            }
        }
    }

    func sleep(for duration: Duration, generation: UInt64) async {
        let sleeper: Task<Void, Never>? = state.withLock { s in
            if s.generation != generation { return nil }
            let task = Task<Void, Never> { _ = try? await Task.sleep(for: duration) }
            s.sleepTask = task
            return task
        }
        guard let sleeper else { return }
        await withTaskCancellationHandler {
            await sleeper.value
        } onCancel: {
            sleeper.cancel()
        }
        state.withLock { s in
            if s.sleepTask == sleeper {
                s.sleepTask = nil
            }
        }
    }
}

/// Keeps one WebSocket to the core open until the calling task is cancelled,
/// reconnecting with backoff. Shared by the event stream and the native bridge.
enum CoreSocketLoop {
    static func run(
        open: @Sendable () throws -> URLSessionWebSocketTask,
        onOpen: @Sendable () async -> Void,
        onMessage: @Sendable (String, URLSessionWebSocketTask) async -> Void,
        backoff: @Sendable (Int) -> Duration = CoreBackoff.delay,
        wakeup: CoreSocketWakeup? = nil
    ) async {
        var attempt = 0
        while !Task.isCancelled {
            let gen = wakeup?.currentGeneration ?? 0
            if let socket = try? open() {
                wakeup?.attachSocket(socket, for: gen)
                let opened = await withTaskCancellationHandler {
                    guard await ping(socket) else { return false }
                    await onOpen()
                    await receive(socket, onMessage: onMessage)
                    return true
                } onCancel: {
                    socket.cancel(with: .goingAway, reason: nil)
                }
                wakeup?.detachSocket(socket)
                socket.cancel(with: .normalClosure, reason: nil)
                if opened { attempt = 0 }
            }
            if Task.isCancelled { break }
            if let wakeup {
                if wakeup.currentGeneration != gen {
                    attempt = 0
                    continue
                }
                await wakeup.sleep(for: backoff(attempt), generation: gen)
                if wakeup.currentGeneration != gen {
                    attempt = 0
                } else {
                    attempt += 1
                }
            } else {
                try? await Task.sleep(for: backoff(attempt))
                attempt += 1
            }
        }
    }

    /// A ping answered means the upgrade succeeded and the core is there.
    private static func ping(_ socket: URLSessionWebSocketTask) async -> Bool {
        await withCheckedContinuation { continuation in
            socket.sendPing { error in continuation.resume(returning: error == nil) }
        }
    }

    private static func receive(
        _ socket: URLSessionWebSocketTask,
        onMessage: @Sendable (String, URLSessionWebSocketTask) async -> Void
    ) async {
        while !Task.isCancelled {
            guard let message = try? await socket.receive() else { return }
            switch message {
            case .string(let text):
                await onMessage(text, socket)
            case .data(let data):
                await onMessage(String(decoding: data, as: UTF8.self), socket)
            @unknown default:
                continue
            }
        }
    }
}

/// WS /api/v1/events as an `AsyncStream`, reconnecting until `stop()`.
final class CoreEventStream: Sendable {
    private let client: CoreClient
    private let backoff: @Sendable (Int) -> Duration
    private let loop = OSAllocatedUnfairLock<Task<Void, Never>?>(initialState: nil)
    private let wakeup = CoreSocketWakeup()

    init(client: CoreClient, backoff: @escaping @Sendable (Int) -> Duration = CoreBackoff.delay) {
        self.client = client
        self.backoff = backoff
    }

    /// Starts listening, replacing any earlier listener. `onConnected` runs on every
    /// (re)connect so the caller can refetch state it may have missed while away.
    func start(onConnected: @escaping @Sendable () async -> Void = {}) -> AsyncStream<CoreEvent> {
        let (stream, continuation) = AsyncStream.makeStream(of: CoreEvent.self, bufferingPolicy: .bufferingNewest(64))
        let client = self.client
        let backoff = self.backoff
        let wakeup = self.wakeup
        let task = Task {
            await CoreSocketLoop.run(
                open: { try client.eventsWebSocket() },
                onOpen: onConnected,
                onMessage: { text, _ in
                    if let event = try? CoreJSON.decoder().decode(CoreEvent.self, from: Data(text.utf8)) {
                        continuation.yield(event)
                    }
                },
                backoff: backoff,
                wakeup: wakeup
            )
            continuation.finish()
        }
        continuation.onTermination = { _ in task.cancel() }
        loop.withLock { current in
            current?.cancel()
            current = task
        }
        return stream
    }

    /// Breaks out of backoff sleep (or any stale socket) immediately.
    func reconnectNow() {
        wakeup.reconnectNow()
    }

    func stop() {
        wakeup.reconnectNow()
        loop.withLock { current in
            current?.cancel()
            current = nil
        }
    }
}
