package com.vera.feature.viewing.data

import com.google.gson.Gson
import com.vera.core.network.HttpClient
import com.vera.feature.viewing.domain.PlaybackStatus
import com.vera.feature.viewing.playback.MonotonicClock
import java.time.Duration
import java.time.Instant
import okhttp3.Interceptor
import okhttp3.MediaType.Companion.toMediaType
import okhttp3.OkHttpClient
import okhttp3.Protocol
import okhttp3.Response
import okhttp3.ResponseBody.Companion.toResponseBody
import org.junit.Assert.assertEquals
import org.junit.Test

/**
 * JVM tests for [HttpPlaybackRemoteDataSource] that prove the clock sample is
 * measured at the real exchange boundary.
 *
 * A stub [Interceptor] answers the request without any network, so the test can
 * verify that:
 *
 *  - the send reading is taken before the request and the receive reading after
 *    the body is read (the two are the monotonic clock's successive readings);
 *  - the round trip is the difference of those readings — a non-zero, real value,
 *    not a fabricated zero;
 *  - the sample carries the snapshot's own `serverTime`.
 *
 * No new test dependency is added: the interceptor is part of OkHttp, which the
 * production client already uses.
 */
class HttpPlaybackRemoteDataSourceTest {

    @Test
    fun `measures the round trip between send and receive`() {
        // The monotonic clock returns t0 for the send reading and t0+250ms for the
        // receive reading, so the measured round trip must be 250ms.
        val sentAt = Instant.parse("2030-01-01T00:00:00Z")
        val receivedAt = sentAt.plusMillis(250)
        val clock = SequenceClock(listOf(sentAt, receivedAt))
        val source = dataSource(clock)

        val snapshot = source.getPlayback("token", SESSION_ID)

        val sample = snapshot.clockSample!!
        assertEquals(sentAt, sample.sentAt)
        assertEquals(receivedAt, sample.receivedAt)
        assertEquals(Duration.ofMillis(250), Duration.between(sample.sentAt, sample.receivedAt))
        assertEquals(PlaybackStatus.Playing, snapshot.state.status)
    }

    @Test
    fun `the sample carries the snapshot's server time`() {
        val clock = SequenceClock(
            listOf(Instant.parse("2030-01-01T00:00:00Z"), Instant.parse("2030-01-01T00:00:00.020Z")),
        )
        val source = dataSource(clock)

        val snapshot = source.getPlayback("token", SESSION_ID)

        assertEquals(snapshot.state.serverTime, snapshot.clockSample!!.serverTime)
    }

    @Test
    fun `the round trip is not artificially zero`() {
        val base = Instant.parse("2030-01-01T00:00:00Z")
        val clock = SequenceClock(listOf(base, base.plusMillis(120)))
        val source = dataSource(clock)

        val snapshot = source.getPlayback("token", SESSION_ID)

        val rtt = Duration.between(snapshot.clockSample!!.sentAt, snapshot.clockSample!!.receivedAt)
        assertEquals(Duration.ofMillis(120), rtt)
    }

    /** Builds the data source with a stub transport and the given clock. */
    private fun dataSource(clock: MonotonicClock): HttpPlaybackRemoteDataSource {
        val interceptor = Interceptor { chain ->
            Response.Builder()
                .request(chain.request())
                .protocol(Protocol.HTTP_1_1)
                .code(200)
                .message("OK")
                .body(RESPONSE_JSON.toResponseBody("application/json".toMediaType()))
                .build()
        }
        val http = HttpClient(
            baseUrl = "http://localhost",
            client = OkHttpClient.Builder().addInterceptor(interceptor).build(),
        )
        return HttpPlaybackRemoteDataSource(http = http, gson = Gson(), monotonicClock = clock)
    }

    /** A monotonic clock that returns a fixed sequence of readings. */
    private class SequenceClock(private val readings: List<Instant>) : MonotonicClock {
        private var index = 0
        override fun now(): Instant = readings[index.coerceAtMost(readings.size - 1)].also { index++ }
    }

    private companion object {
        const val SESSION_ID = "55555555-5555-5555-5555-555555555555"

        val RESPONSE_JSON = """
            {
              "sessionId": "$SESSION_ID",
              "status": "playing",
              "positionMs": 1000,
              "updatedAt": "2026-01-01T00:00:00Z",
              "serverTime": "2026-01-01T00:00:05Z",
              "expectedPositionMs": 1000,
              "revision": 3,
              "controllerId": "11111111-1111-1111-1111-111111111111"
            }
        """.trimIndent()
    }
}
