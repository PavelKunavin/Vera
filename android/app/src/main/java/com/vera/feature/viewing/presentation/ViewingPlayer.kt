package com.vera.feature.viewing.presentation

import android.content.Context
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.aspectRatio
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.material3.Button
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Slider
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.unit.dp
import androidx.compose.ui.viewinterop.AndroidView
import androidx.media3.common.MediaItem
import androidx.media3.common.PlaybackException
import androidx.media3.common.PlaybackParameters
import androidx.media3.common.Player
import androidx.media3.datasource.DefaultHttpDataSource
import androidx.media3.exoplayer.ExoPlayer
import androidx.media3.exoplayer.source.DefaultMediaSourceFactory
import androidx.media3.ui.PlayerView
import com.vera.feature.viewing.domain.PlaybackSource
import com.vera.feature.viewing.domain.PlaybackStatus
import com.vera.feature.viewing.playback.ClockEstimate
import com.vera.feature.viewing.playback.LocalPlaybackState
import com.vera.feature.viewing.playback.LocalPlaybackStatus
import com.vera.feature.viewing.playback.PlaybackAction
import com.vera.feature.viewing.playback.PlaybackSynchronizer
import com.vera.feature.viewing.playback.ServerPlaybackState
import com.vera.feature.viewing.playback.ServerPlaybackStatus
import com.vera.feature.viewing.playback.SpeedCorrector
import com.vera.feature.viewing.playback.SyncDecision
import com.vera.feature.viewing.playback.SyncInput
import com.vera.feature.viewing.playback.SystemMonotonicClock
import kotlinx.coroutines.delay

/**
 * The real video surface for a watching session.
 *
 * The player only *renders*: it never decides play/pause or the position itself.
 * The server-authoritative state ([playback]) is the source of truth, and the
 * ported [PlaybackSynchronizer] is consulted on a short tick to compute the one
 * correction the local player should apply (play, pause, seek or a speed tweak).
 * Because every participant reconciles against the same server state, the group
 * stays in step; the controller's commands go to the backend, which broadcasts the
 * new state to everyone.
 *
 * The clock estimate comes from the ViewModel (which derived it, in the
 * repository, from the *measured* round trip of each snapshot fetch), so the local
 * "now" the synchronizer uses must be read from the same monotonic source: the
 * estimate's frame is only meaningful against [SystemMonotonicClock]. A wall-clock
 * reading here would be off by the (arbitrary) difference between the two clocks'
 * origins.
 *
 * The video URL is authenticated with the bearer token the repository resolved,
 * so the player never has to own the token. The stream is fetched over HTTP with
 * Range support, so seeking resumes without re-downloading the film.
 */
@Composable
fun ViewingPlayer(
    playback: PlaybackUiState,
    controlsPlayback: Boolean,
    onPlay: () -> Unit,
    onPause: () -> Unit,
    onSeek: (Long) -> Unit,
    modifier: Modifier = Modifier,
) {
    val context = LocalContext.current
    val source = playback.source

    // The player is created once per composition and released when it leaves.
    // A DefaultHttpDataSource carries the authorization header the repository
    // resolved; nothing else about the token reaches this layer.
    val exoPlayer = remember(source?.url) {
        if (source == null) null else buildPlayer(context, source)
    }

    DisposableEffect(exoPlayer) {
        onDispose { exoPlayer?.release() }
    }

    // The pure synchronizer, recreated with the player. It is stateless apart
    // from its thresholds; the clock estimate and the server state are passed in
    // on every tick.
    val synchronizer = remember(source?.url) { PlaybackSynchronizer() }
    // The pure speed policy, shared with the synchronizer's bounds.
    val speedCorrector = remember(source?.url) { SpeedCorrector() }

    // The last server state the tick reconciles against, updated whenever the
    // ViewModel publishes a new authoritative state.
    var serverState by remember(source?.url) { mutableStateOf<ServerPlaybackState?>(null) }
    // The latest clock estimate. It is observed state (not read from the stale
    // composition captured by the tick's LaunchedEffect) so the reconciliation
    // loop always uses the newest offset.
    var clockEstimate by remember(source?.url) { mutableStateOf(ClockEstimate.INVALID) }
    // The revision the client has applied, hoisted for the same reason: the tick
    // must see the newest value, not the one captured when it launched.
    var appliedRevision by remember(source?.url) { mutableStateOf(0L) }
    var localPositionMs by remember(source?.url) { mutableLongStateOf(0L) }
    var isPlaying by remember(source?.url) { mutableStateOf(false) }
    var playerError by remember(source?.url) { mutableStateOf<String?>(null) }

    // Rebuild the server state whenever the snapshot moves. The clock offset is
    // not sampled here: it is estimated in the ViewModel from the measured round
    // trip of the fetch, so the UI never fabricates a timing measurement.
    LaunchedEffect(playback.revision, playback.server?.serverTime, playback.status) {
        val snapshot = playback.server ?: return@LaunchedEffect
        serverState = ServerPlaybackState(
            status = when (snapshot.status) {
                PlaybackStatus.Playing -> ServerPlaybackStatus.Playing
                PlaybackStatus.Paused -> ServerPlaybackStatus.Paused
                PlaybackStatus.Unknown -> ServerPlaybackStatus.Unknown
            },
            positionMs = snapshot.positionMs,
            updatedAt = snapshot.updatedAt,
            revision = snapshot.revision,
        )
    }

    // Publish the ViewModel's latest clock estimate and applied revision to the
    // tick loop, so it never operates on a stale value.
    LaunchedEffect(playback.clock) {
        clockEstimate = playback.clock
    }
    LaunchedEffect(playback.revision) {
        appliedRevision = playback.revision
    }

    // The reconciliation tick: read the player, decide, apply. Speed correction is
    // enabled (the synchronizer only uses it for a medium drift with a trustworthy
    // clock) and negotiated with the player's real playback parameters.
    LaunchedEffect(exoPlayer) {
        val player = exoPlayer ?: return@LaunchedEffect
        while (true) {
            delay(TICK_MS)
            val server = serverState ?: continue
            localPositionMs = player.currentPosition.coerceAtLeast(0)
            isPlaying = player.isPlaying
            val localStatus = localStatusOf(player)
            val speed = player.playbackParameters.speed.toDouble()
            val decision = synchronizer.decide(
                SyncInput(
                    server = server,
                    clock = clockEstimate,
                    localNow = SystemMonotonicClock.now(),
                    local = LocalPlaybackState(
                        status = localStatus,
                        positionMs = localPositionMs,
                        speed = speed,
                    ),
                    appliedRevision = appliedRevision,
                    supportsSpeed = true,
                ),
            )
            applyDecision(player, decision, localStatus, speed, speedCorrector)
        }
    }

    // Reflect a player error into a visible message, so the user is told rather
    // than left with a black surface.
    DisposableEffect(exoPlayer) {
        if (exoPlayer == null) return@DisposableEffect onDispose {}
        val listener = object : Player.Listener {
            override fun onPlayerError(error: PlaybackException) {
                playerError = error.errorCodeName
            }

            override fun onPlayerErrorChanged(error: PlaybackException?) {
                if (error == null) playerError = null
            }
        }
        exoPlayer.addListener(listener)
        onDispose { exoPlayer.removeListener(listener) }
    }

    Column(modifier = modifier.fillMaxWidth()) {
        Box(
            modifier = Modifier
                .fillMaxWidth()
                .aspectRatio(16f / 9f),
            contentAlignment = Alignment.Center,
        ) {
            if (exoPlayer != null) {
                AndroidView(
                    factory = { ctx ->
                        PlayerView(ctx).apply {
                            player = exoPlayer
                            // Controls are supplied by the session UI below, so
                            // the group's control policy is enforced in one place.
                            useController = false
                            // The video fills the surface without distorting it.
                            resizeMode = androidx.media3.ui.AspectRatioFrameLayout.RESIZE_MODE_FIT
                        }
                    },
                    modifier = Modifier.fillMaxWidth(),
                )
            }
            if (playback.isLoading && source == null) {
                CircularProgressIndicator()
            } else if (source == null) {
                // The source could not be resolved: tell the user rather than
                // leaving an empty black rectangle.
                Text(
                    text = playback.error?.toUserMessage()
                        ?: "Preparing the video…",
                    style = MaterialTheme.typography.bodyMedium,
                    color = MaterialTheme.colorScheme.onSurfaceVariant,
                )
            }
        }

        if (playerError != null) {
            Spacer(Modifier.height(8.dp))
            Text(
                text = "The video could not be played. It may have ended or the connection was lost.",
                style = MaterialTheme.typography.bodyMedium,
                color = MaterialTheme.colorScheme.error,
            )
        }

        Spacer(Modifier.height(8.dp))

        val duration = exoPlayer?.duration?.takeIf { it > 0 } ?: 0L
        Slider(
            value = localPositionMs.coerceIn(0L, duration.coerceAtLeast(0L)).toFloat(),
            onValueChange = { value -> localPositionMs = value.toLong() },
            onValueChangeFinished = { if (controlsPlayback) onSeek(localPositionMs) },
            valueRange = 0f..duration.coerceAtLeast(1L).toFloat(),
            enabled = controlsPlayback && duration > 0,
            modifier = Modifier.fillMaxWidth(),
        )

        Spacer(Modifier.height(4.dp))

        if (controlsPlayback) {
            Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                if (playback.status.isPlaying || isPlaying) {
                    Button(onClick = onPause) { Text("Pause") }
                } else {
                    Button(onClick = onPlay) { Text("Play") }
                }
            }
        } else {
            Text(
                text = if (playback.status.isPlaying) "The organiser is playing." else "Paused by the organiser.",
                style = MaterialTheme.typography.bodySmall,
                color = MaterialTheme.colorScheme.onSurfaceVariant,
            )
        }
    }
}

/** The media player's state, mapped to the synchronizer's transport vocabulary. */
private fun localStatusOf(player: ExoPlayer): LocalPlaybackStatus = when {
    player.playbackState == Player.STATE_BUFFERING -> LocalPlaybackStatus.Buffering
    player.playbackState == Player.STATE_ENDED -> LocalPlaybackStatus.Ended
    player.isPlaying -> LocalPlaybackStatus.Playing
    else -> LocalPlaybackStatus.Paused
}

/** Builds an ExoPlayer that authenticates with the resolved headers. */
private fun buildPlayer(context: Context, source: PlaybackSource): ExoPlayer {
    val dataSourceFactory = DefaultHttpDataSource.Factory()
        .setDefaultRequestProperties(source.headers)
        .setAllowCrossProtocolRedirects(false)
    val mediaSourceFactory = DefaultMediaSourceFactory(dataSourceFactory)
    return ExoPlayer.Builder(context)
        .setMediaSourceFactory(mediaSourceFactory)
        .build()
        .apply {
            setMediaItem(MediaItem.fromUri(source.url))
            prepare()
        }
}

/** Applies one synchronizer decision to the player. */
private fun applyDecision(
    player: ExoPlayer,
    decision: SyncDecision,
    localStatus: LocalPlaybackStatus,
    currentSpeed: Double,
    speedCorrector: SpeedCorrector,
) {
    when (decision.action) {
        PlaybackAction.NoOp -> Unit
        PlaybackAction.Play -> if (!player.isPlaying) player.play()
        PlaybackAction.Pause -> if (player.isPlaying) player.pause()
        PlaybackAction.Seek -> player.seekTo(decision.seekPositionMs.coerceAtLeast(0L))
        PlaybackAction.AdjustSpeed -> {
            // Only a playing player is adjusted; the corrector also clamps the
            // speed and drops a change too small to be worth applying, so a
            // noisy estimate cannot make the speed flicker.
            val planned = speedCorrector.plan(currentSpeed, decision.targetSpeed, localStatus) ?: return
            player.setPlaybackParameters(PlaybackParameters(planned.toFloat()))
        }
    }
}

private const val TICK_MS = 1000L
