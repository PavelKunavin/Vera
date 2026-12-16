package com.vera.core.network

import java.io.File
import java.io.IOException
import java.text.SimpleDateFormat
import java.util.Date
import java.util.Locale

/**
 * AUTH-TRACE: temporary [AuthTraceSink] that appends events to a file in the
 * app's private storage, so the journal can be copied from the device without
 * Logcat. Remove together with [AuthTrace].
 *
 * Thread-safety: OkHttp event callbacks, the ViewModel (main thread) and the
 * data source (IO thread) all log here, so every read and write is guarded by
 * [lock].
 *
 * Bounded size: when the file grows past [maxBytes] the oldest lines are dropped
 * so only the most recent [maxBytes] bytes are kept. A partially written first
 * line is discarded, so the journal always starts at a full line.
 *
 * It writes only what it is given; call sites pass a method, a path, timings, a
 * source and an exception type — never credentials, tokens, headers or bodies.
 */
class FileAuthTraceSink(
    private val file: File,
    private val maxBytes: Int = DEFAULT_MAX_BYTES,
) : AuthTraceSink, AuthTraceJournalReader {

    private val lock = Any()
    private val formatter = SimpleDateFormat("HH:mm:ss.SSS", Locale.US)

    override fun log(line: String) {
        synchronized(lock) {
            try {
                val entry = "${formatter.format(Date())} $line\n"
                file.appendText(entry)
                trimIfNeeded()
            } catch (_: IOException) {
                // Diagnostics must never break the app or the auth flow.
            }
        }
    }

    override fun readJournal(): String = synchronized(lock) {
        try {
            if (file.exists()) file.readText() else ""
        } catch (_: IOException) {
            ""
        }
    }

    override fun clearJournal() {
        synchronized(lock) {
            try {
                file.writeText("")
            } catch (_: IOException) {
                // Best effort: diagnostics only.
            }
        }
    }

    /** Drops the oldest bytes until the file is at most [maxBytes]. Caller holds [lock]. */
    private fun trimIfNeeded() {
        if (file.length() <= maxBytes) return
        val bytes = file.readBytes()
        if (bytes.size <= maxBytes) return
        val tail = bytes.copyOfRange(bytes.size - maxBytes, bytes.size)
        val firstLineBreak = tail.indexOf('\n'.code.toByte())
        // Skip the partial leading line so the journal starts on a line boundary.
        val start = if (firstLineBreak in 0 until tail.size - 1) firstLineBreak + 1 else 0
        file.writeBytes(tail.copyOfRange(start, tail.size))
    }

    companion object {
        /** AUTH-TRACE: name of the journal inside the app's private files directory. */
        const val DEFAULT_FILE_NAME = "auth-trace.log"

        /** AUTH-TRACE: 256 KiB, the maximum journal size on disk. */
        const val DEFAULT_MAX_BYTES = 256 * 1024
    }
}
