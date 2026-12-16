package com.vera.core.network

import java.util.concurrent.atomic.AtomicLong

/**
 * TEMPORARY diagnostic tracer for the premature-connection-close investigation.
 *
 * Remove as a unit: delete this file, [LogcatAuthTraceSink], and every call site
 * marked with the `AUTH-TRACE` comment. It adds no behaviour beyond emitting
 * lines; it is not a general logging framework.
 *
 * It never receives or logs credentials, tokens, headers or bodies: call sites
 * pass only a method, a path, timings, a source and an exception type.
 *
 * The sink is a no-op until the app installs one, so JVM unit tests (which
 * cannot touch `android.util.Log`) are unaffected.
 */
fun interface AuthTraceSink {
    fun log(line: String)
}

/**
 * AUTH-TRACE: an [AuthTraceSink] that can also read back the accumulated journal
 * (used by the on-device file sink so the copy button has something to copy).
 */
interface AuthTraceJournalReader {
    fun readJournal(): String
    fun clearJournal()
}

/** AUTH-TRACE: temporary tracer. */
object AuthTrace : AuthTraceJournalReader {

    @Volatile
    private var sink: AuthTraceSink = AuthTraceSink { }

    private val counter = AtomicLong(0)

    /** Installs the process-wide sink (the composition root installs the Logcat + file one). */
    fun install(newSink: AuthTraceSink) {
        sink = newSink
    }

    /** Returns a short, process-unique diagnostic id, for example `submit-3`. */
    fun nextId(prefix: String): String = "$prefix-${counter.incrementAndGet()}"

    /** Emits one line: the event name followed by ordered `key=value` fields. */
    fun log(event: String, vararg fields: Pair<String, Any?>) {
        val sb = StringBuilder(event)
        for ((key, value) in fields) {
            sb.append(' ').append(key).append('=').append(value)
        }
        sink.log(sb.toString())
    }

    /** AUTH-TRACE: reads the accumulated journal, or "" when no reader is installed. */
    override fun readJournal(): String = (sink as? AuthTraceJournalReader)?.readJournal().orEmpty()

    /** AUTH-TRACE: clears the accumulated journal, if the installed sink supports it. */
    override fun clearJournal() {
        (sink as? AuthTraceJournalReader)?.clearJournal()
    }
}
