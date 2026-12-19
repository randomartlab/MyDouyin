package dev.margbug.mydouyin.tv.player

import android.content.Context
import android.media.AudioAttributes
import android.media.AudioFocusRequest
import android.media.AudioManager
import android.os.Build
import android.os.Handler
import android.os.Looper
import android.speech.tts.TextToSpeech
import android.speech.tts.UtteranceProgressListener
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import java.util.Locale

/** What the reader shows while reading aloud: the paragraph being read and the speed. */
data class TtsState(val paragraphIndex: Int = -1, val isSpeaking: Boolean = false, val rate: Float = 1f)

/** The system voice and the audio focus it holds. Callbacks arrive on the main thread. */
internal interface SpeechOutput {
    interface Listener {
        fun onUtteranceDone(utteranceId: String)
        /** Another app took the audio focus, or the voice failed to start. */
        fun onInterrupted()
    }

    var listener: Listener?
    fun speak(text: String, utteranceId: String, rate: Float)
    fun stop()
    fun requestFocus(): Boolean
    fun abandonFocus()
    fun shutdown()
}

/**
 * Reads a chapter aloud paragraph by paragraph. [onChapterFinished] runs after the last paragraph;
 * the reader loads the next chapter and calls [speak] again.
 */
internal class NativeTtsController(private val output: SpeechOutput) : SpeechOutput.Listener {
    var state by mutableStateOf(TtsState())
        private set
    var onChapterFinished: (() -> Unit)? = null

    private var paragraphs: List<String> = emptyList()
    /** Bumped on every [speak] and [stop], so a cancelled utterance's callback is ignored. */
    private var generation = 0
    private var chunkEnd = 0

    init {
        output.listener = this
    }

    /** Reads [paragraphs] from [from] on. */
    fun speak(paragraphs: List<String>, from: Int) {
        stop()
        if (!output.requestFocus()) return
        this.paragraphs = paragraphs
        state = state.copy(isSpeaking = true)
        speakFrom(from.coerceIn(0, paragraphs.size))
    }

    fun stop() {
        generation++
        output.stop()
        if (state.isSpeaking) output.abandonFocus()
        state = state.copy(isSpeaking = false, paragraphIndex = -1)
    }

    /** Restarts the paragraph being read at the new speed. */
    fun setRate(rate: Float) {
        state = state.copy(rate = rate)
        if (state.isSpeaking) speak(paragraphs, state.paragraphIndex.coerceAtLeast(0))
    }

    fun release() {
        stop()
        output.listener = null
        output.shutdown()
    }

    override fun onUtteranceDone(utteranceId: String) {
        if (!state.isSpeaking || utteranceId != generation.toString()) return
        val index = state.paragraphIndex
        if (chunkEnd < paragraphs[index].length) speakChunk(chunkEnd) else speakFrom(index + 1)
    }

    override fun onInterrupted() {
        if (state.isSpeaking) stop()
    }

    private fun speakFrom(start: Int) {
        val index = (start until paragraphs.size).firstOrNull { paragraphs[it].isNotBlank() }
        if (index == null) {
            generation++
            output.abandonFocus()
            state = state.copy(isSpeaking = false, paragraphIndex = -1)
            onChapterFinished?.invoke()
            return
        }
        state = state.copy(paragraphIndex = index)
        speakChunk(0)
    }

    // TextToSpeech rejects input longer than 4000 UTF-16 code units.
    private fun speakChunk(start: Int) {
        val text = paragraphs[state.paragraphIndex]
        chunkEnd = minOf(start + 4000, text.length)
        if (chunkEnd < text.length && text[chunkEnd - 1].isHighSurrogate()) chunkEnd--
        output.speak(text.substring(start, chunkEnd), (++generation).toString(), state.rate)
    }

    fun cycleRate() {
        setRate(when (state.rate) {
            1f -> 1.25f
            1.25f -> 1.5f
            1.5f -> 0.8f
            else -> 1f
        })
    }

    companion object {
        /** [onUnavailable] runs when the device has no Chinese voice. */
        fun create(context: Context, onUnavailable: () -> Unit): NativeTtsController =
            NativeTtsController(AndroidSpeechOutput(context.applicationContext, onUnavailable))
    }
}

/** [TextToSpeech] in Simplified Chinese with a spoken-audio focus request. */
private class AndroidSpeechOutput(context: Context, private val onUnavailable: () -> Unit) : SpeechOutput {
    override var listener: SpeechOutput.Listener? = null

    private val main = Handler(Looper.getMainLooper())
    private val audio = context.getSystemService(Context.AUDIO_SERVICE) as AudioManager
    private var ready = false
    private var failed = false
    private var currentId: String? = null
    private var pending: Triple<String, String, Float>? = null
    private var focusRequest: AudioFocusRequest? = null
    private val focusListener = AudioManager.OnAudioFocusChangeListener { change ->
        if (change == AudioManager.AUDIOFOCUS_LOSS || change == AudioManager.AUDIOFOCUS_LOSS_TRANSIENT) {
            main.post { listener?.onInterrupted() }
        }
    }

    private val tts: TextToSpeech = TextToSpeech(context) { status -> main.post { onInit(status) } }

    init {
        tts.setOnUtteranceProgressListener(object : UtteranceProgressListener() {
            override fun onStart(utteranceId: String?) = Unit

            override fun onDone(utteranceId: String?) {
                val id = utteranceId ?: return
                main.post { listener?.onUtteranceDone(id) }
            }

            @Deprecated("Deprecated in Java")
            override fun onError(utteranceId: String?) {
                val id = utteranceId ?: return
                main.post { if (id == currentId) fail() }
            }
        })
    }

    private fun fail() {
        listener?.onInterrupted()
        onUnavailable()
    }

    private fun onInit(status: Int) {
        if (listener == null) return
        val language = if (status == TextToSpeech.SUCCESS) tts.setLanguage(Locale.SIMPLIFIED_CHINESE) else TextToSpeech.LANG_NOT_SUPPORTED
        if (language == TextToSpeech.LANG_MISSING_DATA || language == TextToSpeech.LANG_NOT_SUPPORTED) {
            failed = true
            if (pending != null) fail()
            return
        }
        ready = true
        pending?.let { (text, id, rate) -> speak(text, id, rate) }
        pending = null
    }

    override fun speak(text: String, utteranceId: String, rate: Float) {
        if (failed) return fail()
        if (!ready) {
            pending = Triple(text, utteranceId, rate)
            return
        }
        tts.setSpeechRate(rate)
        currentId = utteranceId
        if (tts.speak(text, TextToSpeech.QUEUE_FLUSH, null, utteranceId) == TextToSpeech.ERROR) fail()
    }

    override fun stop() {
        pending = null
        currentId = null
        if (ready) tts.stop()
    }

    override fun requestFocus(): Boolean {
        val granted = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
            val request = focusRequest ?: AudioFocusRequest.Builder(AudioManager.AUDIOFOCUS_GAIN)
                .setAudioAttributes(
                    AudioAttributes.Builder()
                        .setUsage(AudioAttributes.USAGE_MEDIA)
                        .setContentType(AudioAttributes.CONTENT_TYPE_SPEECH)
                        .build(),
                )
                .setOnAudioFocusChangeListener(focusListener, main)
                .build()
                .also { focusRequest = it }
            audio.requestAudioFocus(request)
        } else {
            @Suppress("DEPRECATION")
            audio.requestAudioFocus(focusListener, AudioManager.STREAM_MUSIC, AudioManager.AUDIOFOCUS_GAIN)
        }
        return granted == AudioManager.AUDIOFOCUS_REQUEST_GRANTED
    }

    override fun abandonFocus() {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
            focusRequest?.let(audio::abandonAudioFocusRequest)
        } else {
            @Suppress("DEPRECATION")
            audio.abandonAudioFocus(focusListener)
        }
    }

    override fun shutdown() {
        pending = null
        tts.shutdown()
    }
}
