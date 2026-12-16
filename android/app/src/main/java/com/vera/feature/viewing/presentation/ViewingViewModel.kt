package com.vera.feature.viewing.presentation

import androidx.lifecycle.ViewModel
import androidx.lifecycle.viewModelScope
import com.vera.feature.catalog.domain.CatalogRepository
import com.vera.feature.catalog.domain.CatalogResult
import com.vera.feature.viewing.domain.Payment
import com.vera.feature.viewing.domain.PaymentStatus
import com.vera.feature.viewing.domain.PlaybackConflict
import com.vera.feature.viewing.domain.PlaybackRepository
import com.vera.feature.viewing.domain.PlaybackSnapshot
import com.vera.feature.viewing.domain.PlaybackState
import com.vera.feature.viewing.data.PlaybackRealtimeSignal
import com.vera.feature.viewing.data.PlaybackRealtimeSource
import com.vera.feature.viewing.playback.ClockEstimator
import com.vera.feature.viewing.domain.SessionStatus
import com.vera.feature.viewing.domain.ViewingError
import com.vera.feature.viewing.domain.ViewingRepository
import com.vera.feature.viewing.domain.ViewingResult
import com.vera.feature.viewing.domain.ViewingSession
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Job
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch
import java.util.UUID

/**
 * Owns the viewing + billing state for one room and drives the single
 * "watch together" flow:
 *
 *   create session → create payment → simulate success → link payment →
 *   confirm payment → start session → watch
 *
 * Each step is one backend call and is retried independently. Idempotency keys
 * are generated once per logical attempt and reused on retry (so a retried create
 * or simulate returns the original result instead of creating a duplicate), which
 * is why they are stored on the state rather than regenerated per call.
 *
 * Once the session is active, the ViewModel also owns real playback: it resolves
 * the session's video source, subscribes to the session's realtime channel and
 * reflects the server-authoritative playback state. The server is the single
 * source of truth: the local player only renders the state, and every command
 * (play/pause/seek) carries the revision the client has applied, so a stale or
 * conflicting command is refused by the backend and the client resynchronises.
 *
 * The backend enforces every rule (organiser-only operations, one payment per
 * session, content and licence availability, the playback controller); this
 * ViewModel only sequences the calls and reflects the reported state.
 */
class ViewingViewModel(
    private val repository: ViewingRepository,
    /** Playback snapshot + commands; null in a build without media wired. */
    private val playbackRepository: PlaybackRepository? = null,
    /** Realtime playback channel; null in a build without realtime wired. */
    private val playbackRealtime: PlaybackRealtimeSource? = null,
    /** Resolves the selected film's title from the public catalog; optional. */
    private val catalogRepository: CatalogRepository? = null,
    /** Amount charged for a session, in minor units. Fixed for this stage. */
    private val amountMinor: Long = DEFAULT_AMOUNT_MINOR,
    private val currency: String = DEFAULT_CURRENCY,
) : ViewModel() {

    private val _uiState = MutableStateFlow(ViewingUiState())
    val uiState: StateFlow<ViewingUiState> = _uiState.asStateFlow()

    private val _sessionExpired = MutableStateFlow(false)
    val sessionExpired: StateFlow<Boolean> = _sessionExpired.asStateFlow()

    /** Stable idempotency keys for the current attempt, reused on retry. */
    private var paymentKey: String = newKey()
    private var simulateKey: String = newKey()

    /** The realtime collection of the watching session, cancelled when it ends. */
    private var playbackSignalsJob: Job? = null

    /**
     * Estimates the local/server clock offset from the measured round trips of
     * the snapshot fetches. It lives here rather than in the composable because
     * the exchange it samples happens in the repository, and a screen recreation
     * must not discard the offset (which would force a fresh, noisy measurement).
     * It is fed only with snapshots that carry a real measurement, so a realtime
     * event never contributes a zero-RTT (bogus) sample.
     */
    private val clockEstimator = ClockEstimator()

    /**
     * Loads the room's sessions and adopts the most recent open one, so returning
     * to the screen resumes an in-progress session rather than starting a new one.
     * Realtime is not required here: the caller re-invokes this on reconnect.
     */
    fun load(roomId: String, currentUserId: String, selectionContentId: String?, selectionVersion: Long, territory: String) {
        _uiState.value = ViewingUiState(
            roomId = roomId,
            currentUserId = currentUserId,
            selectionContentId = selectionContentId,
            selectionVersion = selectionVersion,
            territory = territory,
            step = WatchStep.Preparing,
        )
        resolveSelectionTitle(selectionContentId)
        viewModelScope.launch {
            val result = call { repository.listRoomSessions(roomId) }
            when (result) {
                is ViewingResult.Success -> {
                    val open = result.value.firstOrNull { it.status.isOpen }
                    _uiState.update { it.copy(sessions = result.value) }
                    if (open != null) {
                        adoptSession(open)
                    }
                }

                is ViewingResult.Failure -> handleFailure(result.error)
            }
        }
    }

    /**
     * Resolves the selected film's title from the public catalog, so the screen
     * shows a human title instead of the opaque content id. It is best-effort: a
     * failure leaves the id as the label, which is preferable to hiding the
     * selection entirely.
     */
    private fun resolveSelectionTitle(contentId: String?) {
        val catalog = catalogRepository ?: return
        if (contentId.isNullOrBlank()) return
        viewModelScope.launch {
            val result = try {
                catalog.getContent(contentId)
            } catch (cancel: CancellationException) {
                throw cancel
            } catch (_: Exception) {
                null
            }
            if (result is CatalogResult.Success) {
                val title = result.value.title
                _uiState.update { state ->
                    if (state.selectionContentId == contentId) state.copy(selectionTitle = title) else state
                }
            }
        }
    }

    /**
     * Creates a session for the room's currently selected film, as the organiser.
     * A session must exist before a payment can be made for it.
     */
    fun createSession() {
        val state = _uiState.value
        val contentId = state.selectionContentId ?: return
        if (state.isBusy) return

        _uiState.value = state.copy(isBusy = true, error = null, step = WatchStep.Preparing)
        viewModelScope.launch {
            val result = call {
                repository.createSession(
                    roomId = state.roomId,
                    contentId = contentId,
                    territory = state.territory.ifBlank { DEFAULT_TERRITORY },
                )
            }
            when (result) {
                is ViewingResult.Success -> adoptSession(result.value)
                is ViewingResult.Failure -> handleFailure(result.error)
            }
        }
    }

    /**
     * Pays for the current session through the simulator: create the payment
     * (idempotent), record its success, then link and confirm it so the session
     * becomes ready. Each call is guarded so a retry resumes from the step that
     * did not complete instead of paying twice.
     */
    fun pay() {
        val session = _uiState.value.session ?: return
        if (_uiState.value.isBusy) return

        _uiState.value = _uiState.value.copy(isBusy = true, error = null, step = WatchStep.Paying)
        viewModelScope.launch {
            // 1. Create or reuse the payment for the session.
            val existing = _uiState.value.payment
            val payment = if (existing != null) {
                existing
            } else {
                when (val created = call {
                    repository.createPayment(session.id, amountMinor, currency, paymentKey)
                }) {
                    is ViewingResult.Success -> created.value
                    is ViewingResult.Failure -> {
                        handleFailure(created.error)
                        return@launch
                    }
                }
            }
            _uiState.update { it.copy(payment = payment) }

            // 2. Record the simulated success unless it is already paid.
            val paid = if (payment.status.isPaid) {
                payment
            } else {
                when (val simulated = call { repository.simulatePaymentSuccess(payment.id, simulateKey) }) {
                    is ViewingResult.Success -> simulated.value
                    is ViewingResult.Failure -> {
                        handleFailure(simulated.error)
                        return@launch
                    }
                }
            }
            _uiState.update { it.copy(payment = paid) }

            // 3. Link the paid payment to the session.
            val linked = when (val linkResult = call { repository.linkPayment(session.id, paid.id) }) {
                is ViewingResult.Success -> linkResult.value
                is ViewingResult.Failure -> {
                    handleFailure(linkResult.error)
                    return@launch
                }
            }
            _uiState.update { it.copy(session = linked, step = WatchStep.Confirming) }

            // 4. Confirm it, moving the session to ready.
            val confirmed = when (val confirmResult = call { repository.confirmPayment(session.id) }) {
                is ViewingResult.Success -> confirmResult.value
                is ViewingResult.Failure -> {
                    handleFailure(confirmResult.error)
                    return@launch
                }
            }
            adoptSession(confirmed)
        }
    }

    /** Starts a ready session (organiser only), moving it to active. */
    fun start() {
        val session = _uiState.value.session ?: return
        if (_uiState.value.isBusy) return

        _uiState.value = _uiState.value.copy(isBusy = true, error = null)
        viewModelScope.launch {
            when (val result = call { repository.startSession(session.id) }) {
                is ViewingResult.Success -> adoptSession(result.value)
                is ViewingResult.Failure -> handleFailure(result.error)
            }
        }
    }

    /** Ends a running session (organiser only). */
    fun end() {
        val session = _uiState.value.session ?: return
        if (_uiState.value.isBusy) return

        _uiState.value = _uiState.value.copy(isBusy = true, error = null)
        viewModelScope.launch {
            when (val result = call { repository.endSession(session.id) }) {
                is ViewingResult.Success -> adoptSession(result.value)
                is ViewingResult.Failure -> handleFailure(result.error)
            }
        }
    }

    /**
     * Joins the current session as a participant. Joining is free for room
     * members; the payment is always the organiser's. On success the participant
     * starts watching the session.
     */
    fun join() {
        val session = _uiState.value.session ?: return
        if (_uiState.value.isBusy) return

        _uiState.value = _uiState.value.copy(isBusy = true, error = null)
        viewModelScope.launch {
            when (val result = call { repository.joinSession(session.id) }) {
                is ViewingResult.Success -> {
                    _uiState.update { it.copy(isBusy = false, isJoined = true) }
                    if (session.status == SessionStatus.Active) startWatching(session.id)
                }

                is ViewingResult.Failure -> handleFailure(result.error)
            }
        }
    }

    /** Leaves the finished session and returns to the preparing step. */
    fun reset() {
        stopWatching()
        // A new session starts from a clean clock estimate: any offset measured
        // for the previous session may no longer hold.
        clockEstimator.reset()
        paymentKey = newKey()
        simulateKey = newKey()
        _uiState.update {
            it.copy(
                session = null,
                payment = null,
                isJoined = false,
                isBusy = false,
                error = null,
                step = WatchStep.Preparing,
                playback = PlaybackUiState(),
            )
        }
    }

    override fun onCleared() {
        stopWatching()
        super.onCleared()
    }

    private fun adoptSession(session: ViewingSession) {
        _uiState.update {
            it.copy(
                session = session,
                isBusy = false,
                error = null,
                step = session.status.toStep(),
            )
        }
        if (session.status == SessionStatus.Active) {
            startWatching(session.id)
        } else {
            stopWatching()
        }
    }

    // --- Playback -------------------------------------------------------------

    /**
     * Begins watching [sessionId]: resolves the video source, loads the
     * authoritative playback snapshot and subscribes to the session's realtime
     * channel. It is idempotent per session: a repeated call (a reconnect, a
     * re-adopted session) refreshes the snapshot without stacking subscriptions.
     */
    private fun startWatching(sessionId: String) {
        val playback = playbackRepository ?: return
        if (playbackSignalsJob == null) {
            subscribePlayback(sessionId)
        }
        _uiState.update { it.copy(playback = it.playback.copy(isLoading = true, error = null)) }
        viewModelScope.launch {
            when (val source = playback.videoSource(sessionId)) {
                is ViewingResult.Success -> _uiState.update {
                    it.copy(playback = it.playback.copy(source = source.value))
                }

                is ViewingResult.Failure -> {
                    if (isSessionError(source.error)) {
                        markSessionExpired()
                        return@launch
                    }
                    _uiState.update { it.copy(playback = it.playback.copy(isLoading = false, error = source.error)) }
                    return@launch
                }
            }
            refreshPlayback(sessionId)
        }
    }

    /** Re-fetches the authoritative playback snapshot for [sessionId]. */
    fun refreshPlayback(sessionId: String) {
        val playback = playbackRepository ?: return
        viewModelScope.launch {
            when (val result = playback.getPlayback(sessionId)) {
                is ViewingResult.Success -> applySnapshot(result.value)
                is ViewingResult.Failure -> {
                    if (isSessionError(result.error)) {
                        markSessionExpired()
                        return@launch
                    }
                    _uiState.update { it.copy(playback = it.playback.copy(isLoading = false, error = result.error)) }
                }
            }
        }
    }

    /** Starts playback. Only the controller's command is accepted by the backend. */
    fun play() {
        val session = _uiState.value.session ?: return
        val revision = _uiState.value.playback.revision
        commandPlayback { repo -> repo.play(session.id, revision) }
    }

    /** Pauses playback. */
    fun pause() {
        val session = _uiState.value.session ?: return
        val revision = _uiState.value.playback.revision
        commandPlayback { repo -> repo.pause(session.id, revision) }
    }

    /** Seeks to [positionMs]. */
    fun seek(positionMs: Long) {
        val session = _uiState.value.session ?: return
        val revision = _uiState.value.playback.revision
        commandPlayback { repo -> repo.seek(session.id, revision, positionMs) }
    }

    /**
     * Runs a playback command and applies its result. A revision conflict carries
     * the server's current state, which is applied directly (the client
     * resynchronises instead of retrying); any other failure is shown while the
     * last known state stays on screen.
     */
    private fun commandPlayback(block: suspend (PlaybackRepository) -> ViewingResult<PlaybackState>) {
        val repo = playbackRepository ?: return
        viewModelScope.launch {
            when (val result = call { block(repo) }) {
                is ViewingResult.Success -> applyPlayback(result.value)
                is ViewingResult.Failure -> when (val error = result.error) {
                    is PlaybackConflict -> applyPlayback(error.current)
                    else -> if (isSessionError(error)) {
                        markSessionExpired()
                    } else {
                        _uiState.update { it.copy(playback = it.playback.copy(error = error)) }
                    }
                }
            }
        }
    }

    private fun subscribePlayback(sessionId: String) {
        val realtime = playbackRealtime ?: return
        playbackSignalsJob = viewModelScope.launch {
            realtime.signals(sessionId).collect { signal ->
                when (signal) {
                    is PlaybackRealtimeSignal.Connected -> {
                        _uiState.update { it.copy(playback = it.playback.copy(connection = PlaybackConnection.Connected)) }
                        // A (re)connection may have missed changes: re-fetch the
                        // authoritative snapshot rather than trusting the stream.
                        refreshPlayback(sessionId)
                    }

                    is PlaybackRealtimeSignal.Playback -> applyPlayback(signal.event)
                    is PlaybackRealtimeSignal.SessionChanged -> Unit
                }
            }
        }
    }

    /**
     * Applies a snapshot that carries a measured clock sample: the sample updates
     * the offset estimate (from a real RTT), then the state is applied. Only a
     * snapshot fetched over the measured REST path reaches here; realtime events
     * and command responses do not carry a sample and go through [applyPlayback],
     * so a zero-RTT sample is never fabricated.
     */
    private fun applySnapshot(snapshot: PlaybackSnapshot) {
        val sample = snapshot.clockSample
        if (sample != null) {
            val estimate = clockEstimator.sample(
                sentAt = sample.sentAt,
                receivedAt = sample.receivedAt,
                serverTime = sample.serverTime,
            )
            _uiState.update { it.copy(playback = it.playback.copy(clock = estimate)) }
        }
        applyPlayback(snapshot.state)
    }

    private fun applyPlayback(state: PlaybackState) {
        _uiState.update { current ->
            // Ignore a stale event: only a revision at least as new as the one
            // already applied may replace the state.
            if (state.revision < current.playback.revision) {
                current
            } else {
                // A realtime playback event carries no controllerId, so it is
                // preserved from the snapshot; otherwise the organiser would
                // appear to lose control on the first event.
                val merged = if (state.controllerId == null) {
                    state.copy(controllerId = current.playback.controllerId)
                } else {
                    state
                }
                current.copy(
                    playback = current.playback.copy(
                        server = merged,
                        isLoading = false,
                        error = null,
                    ),
                )
            }
        }
    }

    private fun stopWatching() {
        playbackSignalsJob?.cancel()
        playbackSignalsJob = null
    }

    private fun handleFailure(error: ViewingError) {
        if (isSessionError(error)) {
            _sessionExpired.value = true
            return
        }
        _uiState.update { it.copy(isBusy = false, error = error) }
    }

    /** True when the error means the stored session is no longer usable. */
    private fun isSessionError(error: ViewingError): Boolean =
        error == ViewingError.NoSession || error == ViewingError.Unauthorized

    private fun markSessionExpired() {
        _sessionExpired.value = true
    }

    /** Runs a repository call, mapping an unexpected throw to a visible error. */
    private suspend fun <T> call(block: suspend () -> ViewingResult<T>): ViewingResult<T> =
        try {
            block()
        } catch (cancel: CancellationException) {
            throw cancel
        } catch (_: Exception) {
            ViewingResult.Failure(ViewingError.Server)
        }

    private fun SessionStatus.toStep(): WatchStep = when (this) {
        SessionStatus.PendingPayment -> WatchStep.Paying
        SessionStatus.Ready -> WatchStep.Ready
        SessionStatus.Active -> WatchStep.Watching
        SessionStatus.Ended, SessionStatus.Cancelled, SessionStatus.Expired -> WatchStep.Finished
        SessionStatus.Unknown -> WatchStep.Preparing
    }

    private companion object {
        const val DEFAULT_AMOUNT_MINOR = 599L
        const val DEFAULT_CURRENCY = "USD"
        const val DEFAULT_TERRITORY = "US"

        fun newKey(): String = UUID.randomUUID().toString()
    }
}
