import AVFoundation

/// Reads a chapter aloud paragraph by paragraph with `AVSpeechSynthesizer`. The audio session is
/// `.playback`/`.spokenAudio`, so reading goes on with the screen locked.
@MainActor
final class NativeTTSPlayer: NSObject {
    /// The paragraph now being read.
    var onParagraphChanged: ((Int) -> Void)?
    /// The last paragraph finished; the reader loads the next chapter and calls `speak` again.
    var onChapterFinished: (() -> Void)?

    private(set) var isSpeaking = false
    private(set) var isPaused = false
    private(set) var currentParagraphIndex = 0
    /// `AVSpeechUtterance` rate, between its minimum and maximum.
    private(set) var rate: Float = AVSpeechUtteranceDefaultSpeechRate

    private let synthesizer = AVSpeechSynthesizer()
    private var paragraphs: [String] = []
    /// Bumped on every `speak`/`stop`, so a cancelled utterance's callbacks are ignored.
    private var generation = 0
    private var utteranceGeneration: [ObjectIdentifier: Int] = [:]
    private nonisolated(unsafe) var exclusivityToken: NSObjectProtocol?

    override init() {
        super.init()
        synthesizer.delegate = self
        exclusivityToken = NotificationCenter.default.addObserver(
            forName: .myDouyinPlaybackWillStart, object: nil, queue: .main
        ) { [weak self] note in
            let poster = note.object.map { ObjectIdentifier($0 as AnyObject) }
            MainActor.assumeIsolated {
                guard let self, poster != ObjectIdentifier(self) else { return }
                self.pause()
            }
        }
    }

    deinit {
        if let exclusivityToken { NotificationCenter.default.removeObserver(exclusivityToken) }
    }

    /// Reads `paragraphs` from `index` on.
    func speak(_ paragraphs: [String], from index: Int) {
        synthesizer.stopSpeaking(at: .immediate)
        generation += 1
        utteranceGeneration.removeAll()
        self.paragraphs = paragraphs
        isSpeaking = true
        isPaused = false
        NotificationCenter.default.post(name: .myDouyinPlaybackWillStart, object: self)
        PlaybackEngine.activateAudioSession(mode: .spokenAudio)
        speakParagraph(min(max(0, index), max(0, paragraphs.count)))
    }

    func pause() {
        guard isSpeaking, !isPaused else { return }
        isPaused = synthesizer.pauseSpeaking(at: .word)
    }

    func resume() {
        guard isSpeaking, isPaused else { return }
        NotificationCenter.default.post(name: .myDouyinPlaybackWillStart, object: self)
        isPaused = !synthesizer.continueSpeaking()
    }

    func stop() {
        generation += 1
        isSpeaking = false
        isPaused = false
        synthesizer.stopSpeaking(at: .immediate)
    }

    /// Takes effect from the next paragraph, or at once by restarting the current one.
    func setRate(_ newRate: Float) {
        rate = min(max(newRate, AVSpeechUtteranceMinimumSpeechRate), AVSpeechUtteranceMaximumSpeechRate)
        guard isSpeaking, !isPaused else { return }
        speak(paragraphs, from: currentParagraphIndex)
    }

    private func speakParagraph(_ index: Int) {
        guard isSpeaking else { return }
        guard index < paragraphs.count else {
            isSpeaking = false
            onChapterFinished?()
            return
        }
        currentParagraphIndex = index
        onParagraphChanged?(index)
        let text = paragraphs[index].trimmingCharacters(in: .whitespacesAndNewlines)
        guard !text.isEmpty else {
            speakParagraph(index + 1)
            return
        }
        let utterance = AVSpeechUtterance(string: text)
        utterance.rate = rate
        utterance.voice = AVSpeechSynthesisVoice(language: "zh-CN")
        utterance.postUtteranceDelay = 0.12
        utteranceGeneration[ObjectIdentifier(utterance)] = generation
        synthesizer.speak(utterance)
    }

    private func utteranceFinished(_ id: ObjectIdentifier) {
        guard utteranceGeneration.removeValue(forKey: id) == generation, isSpeaking else { return }
        speakParagraph(currentParagraphIndex + 1)
    }
}

extension NativeTTSPlayer: AVSpeechSynthesizerDelegate {
    nonisolated func speechSynthesizer(_ synthesizer: AVSpeechSynthesizer, didFinish utterance: AVSpeechUtterance) {
        let id = ObjectIdentifier(utterance)
        Task { @MainActor [weak self] in self?.utteranceFinished(id) }
    }
}
