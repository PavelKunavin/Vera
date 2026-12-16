package com.vera.feature.viewing.presentation

import com.vera.feature.viewing.data.PlaybackRealtimeSignal
import com.vera.feature.viewing.data.PlaybackRealtimeSource
import com.vera.feature.viewing.domain.Payment
import com.vera.feature.viewing.domain.PaymentStatus
import com.vera.feature.viewing.domain.PlaybackConflict
import com.vera.feature.viewing.domain.ClockSample
import com.vera.feature.viewing.domain.PlaybackRepository
import com.vera.feature.viewing.domain.PlaybackSnapshot
import com.vera.feature.viewing.domain.PlaybackSource
import com.vera.feature.viewing.domain.PlaybackState
import com.vera.feature.viewing.domain.PlaybackStatus
import com.vera.feature.viewing.domain.SessionParticipant
import com.vera.feature.viewing.domain.SessionStatus
import com.vera.feature.viewing.domain.ViewingError
import com.vera.feature.viewing.domain.ViewingRepository
import com.vera.feature.viewing.domain.ViewingResult
import com.vera.feature.viewing.domain.ViewingSession
import java.time.Instant
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.test.StandardTestDispatcher
import kotlinx.coroutines.test.advanceUntilIdle
import kotlinx.coroutines.test.resetMain
import kotlinx.coroutines.test.runTest
import kotlinx.coroutines.test.setMain
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Test

/** A scripted [ViewingRepository] for ViewModel tests. */
private class FakeViewingRepository(
    var sessionsResult: ViewingResult<List<ViewingSession>> = ViewingResult.Success(emptyList()),
    var sessionResult: ViewingResult<ViewingSession> = ViewingResult.Success(PENDING),
    var createPaymentResult: ViewingResult<Payment> = ViewingResult.Success(PENDING_PAYMENT),
    var simulateResult: ViewingResult<Payment> = ViewingResult.Success(PAID),
    var startResult: ViewingResult<ViewingSession> = ViewingResult.Success(ACTIVE),
    var participantResult: ViewingResult<SessionParticipant> = ViewingResult.Success(PARTICIPANT),
) : ViewingRepository {
    var createSessionCalls = 0
        private set
    var createPaymentCalls = 0
        private set
    var simulateCalls = 0
        private set
    var linkCalls = 0
        private set
    var confirmCalls = 0
        private set
    var startCalls = 0
        private set
    var joinCalls = 0
        private set
    var lastAmountMinor: Long? = null
        private set
    var lastPaymentKey: String? = null
        private set
    var lastSimulateKey: String? = null
        private set

    /** When set, the next createPayment fails once before succeeding. */
    var failNextCreatePayment = false

    override suspend fun listRoomSessions(roomId: String): ViewingResult<List<ViewingSession>> = sessionsResult

    override suspend fun getSession(sessionId: String): ViewingResult<ViewingSession> = sessionResult

    override suspend fun createSession(
        roomId: String,
        contentId: String,
        territory: String,
        expectedViewers: Int?,
        expectedDurationSeconds: Int?,
    ): ViewingResult<ViewingSession> {
        createSessionCalls++
        return sessionResult
    }

    override suspend fun createPayment(
        sessionId: String,
        amountMinor: Long,
        currency: String,
        idempotencyKey: String,
    ): ViewingResult<Payment> {
        createPaymentCalls++
        lastAmountMinor = amountMinor
        lastPaymentKey = idempotencyKey
        if (failNextCreatePayment) {
            failNextCreatePayment = false
            return ViewingResult.Failure(ViewingError.Network)
        }
        return createPaymentResult
    }

    override suspend fun getPayment(paymentId: String): ViewingResult<Payment> = createPaymentResult

    override suspend fun simulatePaymentSuccess(paymentId: String, idempotencyKey: String): ViewingResult<Payment> {
        simulateCalls++
        lastSimulateKey = idempotencyKey
        return simulateResult
    }

    override suspend fun linkPayment(sessionId: String, paymentId: String): ViewingResult<ViewingSession> {
        linkCalls++
        return sessionResult
    }

    override suspend fun confirmPayment(sessionId: String): ViewingResult<ViewingSession> {
        confirmCalls++
        return sessionResult
    }

    override suspend fun startSession(sessionId: String): ViewingResult<ViewingSession> {
        startCalls++
        return startResult
    }

    override suspend fun endSession(sessionId: String): ViewingResult<ViewingSession> {
        return startResult
    }

    override suspend fun joinSession(sessionId: String): ViewingResult<SessionParticipant> {
        joinCalls++
        return participantResult
    }

    companion object {
        const val OWNER_ID = "11111111-1111-1111-1111-111111111111"
        const val ROOM_ID = "22222222-2222-2222-2222-222222222222"
        const val CONTENT_ID = "44444444-4444-4444-4444-444444444444"
        const val SESSION_ID = "55555555-5555-5555-5555-555555555555"
        const val PAYMENT_ID = "66666666-6666-6666-6666-666666666666"

        val PENDING = ViewingSession(
            id = SESSION_ID,
            roomId = ROOM_ID,
            contentId = CONTENT_ID,
            contentType = "movie",
            episodeId = null,
            organizerId = OWNER_ID,
            status = SessionStatus.PendingPayment,
            territory = "US",
            paymentId = null,
            license = null,
            createdAt = null,
            updatedAt = null,
            participants = emptyList(),
        )

        val ACTIVE = PENDING.copy(status = SessionStatus.Active)

        val READY = PENDING.copy(status = SessionStatus.Ready)

        val PAID = Payment(
            id = PAYMENT_ID,
            payerId = OWNER_ID,
            viewingSessionId = SESSION_ID,
            amountMinor = 599L,
            currency = "USD",
            status = PaymentStatus.Paid,
            paidAt = null,
        )

        val PENDING_PAYMENT = PAID.copy(status = PaymentStatus.Pending, paidAt = null)

        val PARTICIPANT = SessionParticipant(accountId = OWNER_ID, role = "organizer", state = "active")
    }
}

/** A scripted [PlaybackRepository] for ViewModel playback tests. */
private class FakePlaybackRepository(
    var snapshot: PlaybackState = PLAYING,
    var sourceResult: ViewingResult<PlaybackSource> = ViewingResult.Success(SOURCE),
    var commandResult: ViewingResult<PlaybackState> = ViewingResult.Success(PLAYING),
    var snapshotError: ViewingError? = null,
    var clockSample: ClockSample? = DEFAULT_SAMPLE,
) : PlaybackRepository {
    var getCalls = 0
        private set
    var playCalls = 0
        private set
    var pauseCalls = 0
        private set
    var seekCalls = 0
        private set
    var lastExpectedRevision: Long? = null
        private set
    var lastPositionMs: Long? = null
        private set

    override suspend fun getPlayback(sessionId: String): ViewingResult<PlaybackSnapshot> {
        getCalls++
        snapshotError?.let { return ViewingResult.Failure(it) }
        return ViewingResult.Success(PlaybackSnapshot(state = snapshot, clockSample = clockSample))
    }

    override suspend fun play(sessionId: String, expectedRevision: Long, idempotencyKey: String?): ViewingResult<PlaybackState> {
        playCalls++
        lastExpectedRevision = expectedRevision
        return commandResult
    }

    override suspend fun pause(sessionId: String, expectedRevision: Long, idempotencyKey: String?): ViewingResult<PlaybackState> {
        pauseCalls++
        lastExpectedRevision = expectedRevision
        return commandResult
    }

    override suspend fun seek(
        sessionId: String,
        expectedRevision: Long,
        positionMs: Long,
        idempotencyKey: String?,
    ): ViewingResult<PlaybackState> {
        seekCalls++
        lastExpectedRevision = expectedRevision
        lastPositionMs = positionMs
        return commandResult
    }

    override suspend fun videoSource(sessionId: String): ViewingResult<PlaybackSource> = sourceResult

    companion object {
        val T0: Instant = Instant.parse("2026-01-01T00:00:00Z")
        val PLAYING = PlaybackState(
            sessionId = FakeViewingRepository.SESSION_ID,
            status = PlaybackStatus.Playing,
            positionMs = 1_000,
            expectedPositionMs = 1_000,
            serverTime = T0,
            updatedAt = T0,
            revision = 4,
            controllerId = FakeViewingRepository.OWNER_ID,
        )
        val SOURCE = PlaybackSource(url = "http://localhost/video", headers = mapOf("Authorization" to "Bearer t"))

        /** A 20ms round trip whose midpoint is exactly [T0]. */
        val DEFAULT_SAMPLE = ClockSample(
            sentAt = T0.minus(java.time.Duration.ofMillis(10)),
            receivedAt = T0.plus(java.time.Duration.ofMillis(10)),
            serverTime = T0,
        )
    }
}

/** A scripted realtime source whose signals a test can push. */
private class FakePlaybackRealtimeSource : PlaybackRealtimeSource {
    val signals = MutableSharedFlow<PlaybackRealtimeSignal>(extraBufferCapacity = 16)
    override fun signals(sessionId: String): Flow<PlaybackRealtimeSignal> = signals
}

/** Null-object realtime source for tests that do not exercise reconnection. */
private object NoopPlaybackRealtimeSource : PlaybackRealtimeSource {
    override fun signals(sessionId: String): Flow<PlaybackRealtimeSignal> = MutableSharedFlow()
}

@OptIn(ExperimentalCoroutinesApi::class)
class ViewingViewModelTest {

    private val dispatcher = StandardTestDispatcher()

    @Before
    fun setUp() {
        Dispatchers.setMain(dispatcher)
    }

    @After
    fun tearDown() {
        Dispatchers.resetMain()
    }

    private suspend fun ViewingViewModel.loadOwner() = load(
        roomId = FakeViewingRepository.ROOM_ID,
        currentUserId = FakeViewingRepository.OWNER_ID,
        selectionContentId = FakeViewingRepository.CONTENT_ID,
        selectionVersion = 1,
        territory = "US",
    )

    @Test
    fun `load adopts the most recent open session`() = runTest(dispatcher) {
        val repo = FakeViewingRepository(sessionsResult = ViewingResult.Success(listOf(FakeViewingRepository.PENDING)))
        val vm = ViewingViewModel(repo)

        vm.loadOwner()
        advanceUntilIdle()

        assertEquals(WatchStep.Paying, vm.uiState.value.step)
        assertTrue(vm.uiState.value.isOrganizer)
    }

    @Test
    fun `createSession puts the session in the paying step`() = runTest(dispatcher) {
        val repo = FakeViewingRepository(sessionResult = ViewingResult.Success(FakeViewingRepository.PENDING))
        val vm = ViewingViewModel(repo)
        vm.loadOwner()
        advanceUntilIdle()

        vm.createSession()
        advanceUntilIdle()

        assertEquals(1, repo.createSessionCalls)
        assertEquals(WatchStep.Paying, vm.uiState.value.step)
    }

    @Test
    fun `the full pay flow links and confirms the payment`() = runTest(dispatcher) {
        val repo = FakeViewingRepository(
            sessionsResult = ViewingResult.Success(listOf(FakeViewingRepository.PENDING)),
            sessionResult = ViewingResult.Success(FakeViewingRepository.READY),
            createPaymentResult = ViewingResult.Success(FakeViewingRepository.PENDING_PAYMENT),
            simulateResult = ViewingResult.Success(FakeViewingRepository.PAID),
        )
        val vm = ViewingViewModel(repo)
        vm.loadOwner()
        advanceUntilIdle()

        vm.pay()
        advanceUntilIdle()

        assertEquals(1, repo.createPaymentCalls)
        assertEquals(1, repo.simulateCalls)
        assertEquals(1, repo.linkCalls)
        assertEquals(1, repo.confirmCalls)
        assertEquals(WatchStep.Ready, vm.uiState.value.step)
        assertEquals(599L, repo.lastAmountMinor)
    }

    @Test
    fun `a retried pay reuses the idempotency keys and does not double-charge`() = runTest(dispatcher) {
        val repo = FakeViewingRepository(
            sessionsResult = ViewingResult.Success(listOf(FakeViewingRepository.PENDING)),
            sessionResult = ViewingResult.Success(FakeViewingRepository.READY),
            createPaymentResult = ViewingResult.Success(FakeViewingRepository.PENDING_PAYMENT),
            simulateResult = ViewingResult.Success(FakeViewingRepository.PAID),
        )
        repo.failNextCreatePayment = true
        val vm = ViewingViewModel(repo)
        vm.loadOwner()
        advanceUntilIdle()

        vm.pay()
        advanceUntilIdle()
        // The first attempt failed before a payment existed; retry.
        assertNull(vm.uiState.value.payment)
        val firstKey = repo.lastPaymentKey

        vm.pay()
        advanceUntilIdle()

        assertEquals(1, repo.createPaymentCalls - 1) // one failure, one success
        assertEquals(firstKey, repo.lastPaymentKey)
        assertEquals(WatchStep.Ready, vm.uiState.value.step)
    }

    @Test
    fun `start moves an active session to watching`() = runTest(dispatcher) {
        val repo = FakeViewingRepository(
            sessionsResult = ViewingResult.Success(listOf(FakeViewingRepository.READY)),
        )
        val vm = ViewingViewModel(repo)
        vm.loadOwner()
        advanceUntilIdle()

        vm.start()
        advanceUntilIdle()

        assertEquals(1, repo.startCalls)
        assertEquals(WatchStep.Watching, vm.uiState.value.step)
    }

    @Test
    fun `join records participation`() = runTest(dispatcher) {
        val repo = FakeViewingRepository(
            sessionsResult = ViewingResult.Success(listOf(FakeViewingRepository.ACTIVE)),
        )
        val vm = ViewingViewModel(repo)
        vm.loadOwner()
        advanceUntilIdle()

        vm.join()
        advanceUntilIdle()

        assertEquals(1, repo.joinCalls)
        assertTrue(vm.uiState.value.isJoined)
    }

    @Test
    fun `a non-organiser is not offered organiser actions`() = runTest(dispatcher) {
        val other = FakeViewingRepository.PENDING.copy(organizerId = "99999999-9999-9999-9999-999999999999")
        val repo = FakeViewingRepository(sessionsResult = ViewingResult.Success(listOf(other)))
        val vm = ViewingViewModel(repo)

        vm.load(
            roomId = FakeViewingRepository.ROOM_ID,
            currentUserId = FakeViewingRepository.OWNER_ID,
            selectionContentId = FakeViewingRepository.CONTENT_ID,
            selectionVersion = 1,
            territory = "US",
        )
        advanceUntilIdle()

        assertFalse(vm.uiState.value.isOrganizer)
    }

    @Test
    fun `a rejected session marks the session expired`() = runTest(dispatcher) {
        val repo = FakeViewingRepository(sessionsResult = ViewingResult.Failure(ViewingError.NoSession))
        val vm = ViewingViewModel(repo)

        vm.loadOwner()
        advanceUntilIdle()

        assertTrue(vm.sessionExpired.value)
    }

    @Test
    fun `a conflict is shown without expiring the session`() = runTest(dispatcher) {
        val repo = FakeViewingRepository(
            sessionsResult = ViewingResult.Success(listOf(FakeViewingRepository.READY)),
            startResult = ViewingResult.Failure(ViewingError.Conflict("invalid_transition", "no")),
        )
        val vm = ViewingViewModel(repo)
        vm.loadOwner()
        advanceUntilIdle()

        vm.start()
        advanceUntilIdle()

        assertFalse(vm.sessionExpired.value)
        assertEquals(
            ViewingError.Conflict("invalid_transition", "no"),
            vm.uiState.value.error,
        )
    }

    @Test
    fun `creating a session with no selected film is a no-op`() = runTest(dispatcher) {
        val repo = FakeViewingRepository()
        val vm = ViewingViewModel(repo)
        vm.load(
            roomId = FakeViewingRepository.ROOM_ID,
            currentUserId = FakeViewingRepository.OWNER_ID,
            selectionContentId = null,
            selectionVersion = 0,
            territory = "US",
        )
        advanceUntilIdle()

        vm.createSession()
        advanceUntilIdle()

        assertEquals(0, repo.createSessionCalls)
    }

    @Test
    fun `reset returns to the preparing step`() = runTest(dispatcher) {
        val repo = FakeViewingRepository(sessionsResult = ViewingResult.Success(listOf(FakeViewingRepository.ACTIVE)))
        val vm = ViewingViewModel(repo)
        vm.loadOwner()
        advanceUntilIdle()

        vm.reset()

        assertEquals(WatchStep.Preparing, vm.uiState.value.step)
        assertNull(vm.uiState.value.session)
    }

    // --- Playback -------------------------------------------------------------

    @Test
    fun `an active session resolves the video source and playback snapshot`() = runTest(dispatcher) {
        val repo = FakeViewingRepository(sessionsResult = ViewingResult.Success(listOf(FakeViewingRepository.ACTIVE)))
        val playback = FakePlaybackRepository()
        val vm = ViewingViewModel(
            repo,
            playbackRepository = playback,
            playbackRealtime = NoopPlaybackRealtimeSource,
        )

        vm.loadOwner()
        advanceUntilIdle()

        assertEquals(WatchStep.Watching, vm.uiState.value.step)
        assertEquals(1, playback.getCalls)
        assertEquals(FakePlaybackRepository.SOURCE, vm.uiState.value.playback.source)
        assertEquals(FakePlaybackRepository.PLAYING, vm.uiState.value.playback.server)
        assertTrue(vm.uiState.value.showsPlayer)
    }

    @Test
    fun `play sends the applied revision`() = runTest(dispatcher) {
        val repo = FakeViewingRepository(sessionsResult = ViewingResult.Success(listOf(FakeViewingRepository.ACTIVE)))
        val playback = FakePlaybackRepository()
        val vm = ViewingViewModel(
            repo,
            playbackRepository = playback,
            playbackRealtime = NoopPlaybackRealtimeSource,
        )
        vm.loadOwner()
        advanceUntilIdle()

        vm.play()
        advanceUntilIdle()

        assertEquals(1, playback.playCalls)
        assertEquals(FakePlaybackRepository.PLAYING.revision, playback.lastExpectedRevision)
    }

    @Test
    fun `pause sends the applied revision`() = runTest(dispatcher) {
        val repo = FakeViewingRepository(sessionsResult = ViewingResult.Success(listOf(FakeViewingRepository.ACTIVE)))
        val playback = FakePlaybackRepository()
        val vm = ViewingViewModel(
            repo,
            playbackRepository = playback,
            playbackRealtime = NoopPlaybackRealtimeSource,
        )
        vm.loadOwner()
        advanceUntilIdle()

        vm.pause()
        advanceUntilIdle()

        assertEquals(1, playback.pauseCalls)
        assertEquals(FakePlaybackRepository.PLAYING.revision, playback.lastExpectedRevision)
    }

    @Test
    fun `seek sends the revision and position`() = runTest(dispatcher) {
        val repo = FakeViewingRepository(sessionsResult = ViewingResult.Success(listOf(FakeViewingRepository.ACTIVE)))
        val playback = FakePlaybackRepository()
        val vm = ViewingViewModel(
            repo,
            playbackRepository = playback,
            playbackRealtime = NoopPlaybackRealtimeSource,
        )
        vm.loadOwner()
        advanceUntilIdle()

        vm.seek(12_345L)
        advanceUntilIdle()

        assertEquals(1, playback.seekCalls)
        assertEquals(FakePlaybackRepository.PLAYING.revision, playback.lastExpectedRevision)
        assertEquals(12_345L, playback.lastPositionMs)
    }

    @Test
    fun `a playback conflict applies the server state`() = runTest(dispatcher) {
        val repo = FakeViewingRepository(sessionsResult = ViewingResult.Success(listOf(FakeViewingRepository.ACTIVE)))
        val server = FakePlaybackRepository.PLAYING.copy(
            revision = 9,
            positionMs = 5_000,
            expectedPositionMs = 5_000,
        )
        val playback = FakePlaybackRepository(commandResult = ViewingResult.Failure(PlaybackConflict(server)))
        val vm = ViewingViewModel(
            repo,
            playbackRepository = playback,
            playbackRealtime = NoopPlaybackRealtimeSource,
        )
        vm.loadOwner()
        advanceUntilIdle()

        vm.play()
        advanceUntilIdle()

        assertEquals(server, vm.uiState.value.playback.server)
        assertNull(vm.uiState.value.playback.error)
    }

    @Test
    fun `a realtime reconnect re-fetches the authoritative snapshot`() = runTest(dispatcher) {
        val repo = FakeViewingRepository(sessionsResult = ViewingResult.Success(listOf(FakeViewingRepository.ACTIVE)))
        val playback = FakePlaybackRepository()
        val realtime = FakePlaybackRealtimeSource()
        val vm = ViewingViewModel(
            repo,
            playbackRepository = playback,
            playbackRealtime = realtime,
        )
        vm.loadOwner()
        advanceUntilIdle()
        assertEquals(1, playback.getCalls)

        realtime.signals.tryEmit(PlaybackRealtimeSignal.Connected)
        advanceUntilIdle()

        assertEquals(2, playback.getCalls)
        assertEquals(PlaybackConnection.Connected, vm.uiState.value.playback.connection)
    }

    @Test
    fun `a realtime playback event applies and preserves the controller`() = runTest(dispatcher) {
        val repo = FakeViewingRepository(sessionsResult = ViewingResult.Success(listOf(FakeViewingRepository.ACTIVE)))
        val playback = FakePlaybackRepository()
        val realtime = FakePlaybackRealtimeSource()
        val vm = ViewingViewModel(
            repo,
            playbackRepository = playback,
            playbackRealtime = realtime,
        )
        vm.loadOwner()
        advanceUntilIdle()

        val event = FakePlaybackRepository.PLAYING.copy(
            revision = 5,
            status = PlaybackStatus.Paused,
            controllerId = null,
        )
        realtime.signals.tryEmit(PlaybackRealtimeSignal.Playback(event))
        advanceUntilIdle()

        assertEquals(5L, vm.uiState.value.playback.revision)
        assertEquals(PlaybackStatus.Paused, vm.uiState.value.playback.status)
        assertEquals(FakeViewingRepository.OWNER_ID, vm.uiState.value.playback.controllerId)
    }

    @Test
    fun `a measured snapshot yields a valid clock estimate`() = runTest(dispatcher) {
        val repo = FakeViewingRepository(sessionsResult = ViewingResult.Success(listOf(FakeViewingRepository.ACTIVE)))
        val playback = FakePlaybackRepository()
        val vm = ViewingViewModel(
            repo,
            playbackRepository = playback,
            playbackRealtime = NoopPlaybackRealtimeSource,
        )
        vm.loadOwner()
        advanceUntilIdle()

        val estimate = vm.uiState.value.playback.clock
        assertTrue(estimate.valid)
        // The sample's midpoint is exactly the server time, so the offset is zero
        // and the round trip is the measured 20ms.
        assertEquals(java.time.Duration.ZERO, estimate.offset)
        assertEquals(java.time.Duration.ofMillis(20), estimate.rtt)
    }

    @Test
    fun `a snapshot without a sample keeps the previous estimate`() = runTest(dispatcher) {
        val repo = FakeViewingRepository(sessionsResult = ViewingResult.Success(listOf(FakeViewingRepository.ACTIVE)))
        val playback = FakePlaybackRepository(clockSample = null)
        val vm = ViewingViewModel(
            repo,
            playbackRepository = playback,
            playbackRealtime = NoopPlaybackRealtimeSource,
        )
        vm.loadOwner()
        advanceUntilIdle()

        // No measured exchange has happened, so no estimate is available; a
        // realtime event must not fabricate one.
        assertFalse(vm.uiState.value.playback.clock.valid)
    }

    @Test
    fun `a stale realtime event is ignored`() = runTest(dispatcher) {
        val repo = FakeViewingRepository(sessionsResult = ViewingResult.Success(listOf(FakeViewingRepository.ACTIVE)))
        val playback = FakePlaybackRepository()
        val realtime = FakePlaybackRealtimeSource()
        val vm = ViewingViewModel(
            repo,
            playbackRepository = playback,
            playbackRealtime = realtime,
        )
        vm.loadOwner()
        advanceUntilIdle()

        val stale = FakePlaybackRepository.PLAYING.copy(revision = 1, status = PlaybackStatus.Paused)
        realtime.signals.tryEmit(PlaybackRealtimeSignal.Playback(stale))
        advanceUntilIdle()

        assertEquals(FakePlaybackRepository.PLAYING.revision, vm.uiState.value.playback.revision)
        assertEquals(PlaybackStatus.Playing, vm.uiState.value.playback.status)
    }
}
