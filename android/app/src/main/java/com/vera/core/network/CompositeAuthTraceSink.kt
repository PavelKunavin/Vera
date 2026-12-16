package com.vera.core.network

/**
 * AUTH-TRACE: temporary sink that fans a single [AuthTrace] line out to several
 * sinks (Logcat and the on-device file). Journal reads are answered by the first
 * delegate that can provide them. Remove together with [AuthTrace].
 */
class CompositeAuthTraceSink(
    private vararg val sinks: AuthTraceSink,
) : AuthTraceSink, AuthTraceJournalReader {

    override fun log(line: String) {
        for (sink in sinks) sink.log(line)
    }

    override fun readJournal(): String {
        val journals = sinks.filterIsInstance<AuthTraceJournalReader>().map { it.readJournal() }
        return journals.firstOrNull { it.isNotBlank() } ?: journals.firstOrNull() ?: ""
    }

    override fun clearJournal() {
        sinks.filterIsInstance<AuthTraceJournalReader>().forEach { it.clearJournal() }
    }
}
