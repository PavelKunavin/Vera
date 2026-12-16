package com.vera.core.network

import java.io.File
import java.nio.file.Files
import java.util.concurrent.CountDownLatch
import java.util.concurrent.Executors
import java.util.concurrent.TimeUnit
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test

/**
 * JVM unit tests for the AUTH-TRACE on-device file sink: the thread-safety and
 * bounded-size guarantees the copy button relies on. No Android framework is
 * involved, so these run as plain unit tests.
 */
class FileAuthTraceSinkTest {

    private fun tempFile(): File =
        File(Files.createTempDirectory("vera-trace").toFile(), FileAuthTraceSink.DEFAULT_FILE_NAME)

    @Test
    fun `returns what was logged`() {
        val sink = FileAuthTraceSink(tempFile())

        sink.log("vm.submitStart id=submit-1 source=Button")
        sink.log("httpds.executeStart method=POST path=/auth/register")

        val journal = sink.readJournal()
        assertTrue(journal.contains("vm.submitStart id=submit-1 source=Button"))
        assertTrue(journal.contains("httpds.executeStart method=POST path=/auth/register"))
    }

    @Test
    fun `empty journal reads as empty string`() {
        val sink = FileAuthTraceSink(tempFile())
        assertEquals("", sink.readJournal())
    }

    @Test
    fun `clearJournal empties the journal`() {
        val sink = FileAuthTraceSink(tempFile())
        sink.log("event a=1")
        sink.clearJournal()
        assertEquals("", sink.readJournal())
    }

    @Test
    fun `file never exceeds the configured maximum`() {
        val file = tempFile()
        val max = 4 * 1024
        val sink = FileAuthTraceSink(file, maxBytes = max)

        // Write well past the cap; each line is far larger than a trimmed result.
        repeat(2_000) { i ->
            sink.log("okhttp.responseHeadersEnd method=POST path=/auth/register code=500 seq=$i padding=${"x".repeat(80)}")
        }

        assertTrue("file was ${file.length()} bytes, expected <= $max", file.length() <= max)
        // The journal must still start on a full line (no partial first entry).
        val firstLine = sink.readJournal().lineSequence().first()
        assertTrue("first line looks partial: $firstLine", firstLine.contains("okhttp.responseHeadersEnd"))
    }

    @Test
    fun `concurrent writes are thread-safe and leave only whole lines`() {
        val file = tempFile()
        val sink = FileAuthTraceSink(file, maxBytes = 64 * 1024)
        val threads = 8
        val perThread = 200
        val start = CountDownLatch(1)
        val pool = Executors.newFixedThreadPool(threads)

        try {
            repeat(threads) { t ->
                pool.submit {
                    start.await()
                    repeat(perThread) { i -> sink.log("vm.submitEnd id=submit-$t-$i source=Ime result=Success") }
                }
            }
            start.countDown()
            pool.shutdown()
            assertTrue("threads did not finish", pool.awaitTermination(30, TimeUnit.SECONDS))
        } finally {
            pool.shutdownNow()
        }

        // Every non-empty line must be a complete entry, never two interleaved
        // writes and never a torn line. Reading concurrently with writes must not
        // throw either.
        val text = sink.readJournal()
        val lines = text.lineSequence().filter { it.isNotBlank() }.toList()
        assertTrue("expected entries, got none", lines.isNotEmpty())
        assertTrue(
            "every line must be a complete vm.submitEnd entry",
            lines.all { it.contains("vm.submitEnd id=submit-") && it.contains("result=Success") },
        )
        assertTrue("file must stay within the cap", file.length() <= 64 * 1024)
    }

    @Test
    fun `journal lines carry no credentials`() {
        // The tracer is only ever handed method/path/timing/source/exception-type
        // fields. This asserts the sink stores lines verbatim and adds nothing that
        // could smuggle a secret in.
        val sink = FileAuthTraceSink(tempFile())
        sink.log("httpds.executeStart method=POST path=/auth/register")

        val journal = sink.readJournal()
        assertTrue(
            "journal must not contain credentials, tokens or headers",
            !journal.contains("password", ignoreCase = true) &&
                !journal.contains("authorization", ignoreCase = true) &&
                !journal.contains("@", ignoreCase = false) &&
                !journal.contains("Bearer", ignoreCase = true),
        )
    }
}
