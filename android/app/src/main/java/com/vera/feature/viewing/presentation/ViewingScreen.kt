package com.vera.feature.viewing.presentation

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Button
import androidx.compose.material3.Card
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import com.vera.feature.viewing.domain.PaymentStatus
import com.vera.feature.viewing.domain.SessionStatus
import com.vera.feature.viewing.domain.ViewingSession

/**
 * The viewing + billing screen for one room. It shows the room's film selection,
 * the current session and its progress through the single "watch together" flow,
 * and the actions the signed-in account may take. When the session is active it
 * shows the real video player, driven by the server-authoritative playback state.
 * It is stateless.
 */
@Composable
fun ViewingScreen(
    state: ViewingUiState,
    onBack: () -> Unit,
    onCreateSession: () -> Unit,
    onPay: () -> Unit,
    onStart: () -> Unit,
    onEnd: () -> Unit,
    onJoin: () -> Unit,
    onReset: () -> Unit,
    onPlay: () -> Unit,
    onPause: () -> Unit,
    onSeek: (Long) -> Unit,
    modifier: Modifier = Modifier,
) {
    Column(modifier = modifier.padding(24.dp)) {
        Row(modifier = Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
            TextButton(onClick = onBack) { Text("Back") }
        }
        Spacer(Modifier.height(8.dp))
        Text(
            text = "Watch together",
            style = MaterialTheme.typography.headlineSmall,
            fontWeight = FontWeight.SemiBold,
        )
        Spacer(Modifier.height(4.dp))
        Text(
            text = "One film, one session, one payment by the organiser.",
            style = MaterialTheme.typography.bodyMedium,
            color = MaterialTheme.colorScheme.onSurfaceVariant,
        )

        Spacer(Modifier.height(16.dp))

        SelectionSummary(state)

        Spacer(Modifier.height(16.dp))

        when {
            state.isBusy -> Box(modifier = Modifier.fillMaxWidth(), contentAlignment = Alignment.Center) {
                CircularProgressIndicator()
            }

            state.session == null -> {
                Text(
                    text = "No session for this room yet.",
                    style = MaterialTheme.typography.bodyLarge,
                )
                Spacer(Modifier.height(12.dp))
                Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    Button(onClick = onCreateSession, enabled = state.canCreate) {
                        Text("Create a session")
                    }
                }
                if (state.selectionContentId == null) {
                    Spacer(Modifier.height(8.dp))
                    Text(
                        text = "Choose a film in the room first.",
                        style = MaterialTheme.typography.bodyMedium,
                        color = MaterialTheme.colorScheme.onSurfaceVariant,
                    )
                }
            }

            state.showsPlayer -> PlayerSection(
                state = state,
                onPlay = onPlay,
                onPause = onPause,
                onSeek = onSeek,
                onEnd = onEnd,
                onReset = onReset,
            )

            else -> SessionControls(
                state = state,
                onPay = onPay,
                onStart = onStart,
                onEnd = onEnd,
                onJoin = onJoin,
                onReset = onReset,
            )
        }

        if (state.error != null) {
            Spacer(Modifier.height(16.dp))
            Text(
                text = state.error.toUserMessage(),
                style = MaterialTheme.typography.bodyMedium,
                color = MaterialTheme.colorScheme.error,
            )
        }
    }
}

/**
 * The watching section: the server-authoritative player plus the controls the
 * caller is allowed to use. The organiser may command playback; other
 * participants watch the same state but cannot change it.
 */
@Composable
private fun PlayerSection(
    state: ViewingUiState,
    onPlay: () -> Unit,
    onPause: () -> Unit,
    onSeek: (Long) -> Unit,
    onEnd: () -> Unit,
    onReset: () -> Unit,
) {
    Column {
        if (state.selectionTitle != null) {
            Text(
                text = "Now watching: ${state.selectionTitle}",
                style = MaterialTheme.typography.titleMedium,
            )
            Spacer(Modifier.height(8.dp))
        }

        ViewingPlayer(
            playback = state.playback,
            controlsPlayback = state.controlsPlayback,
            onPlay = onPlay,
            onPause = onPause,
            onSeek = onSeek,
        )

        if (state.playback.connection == PlaybackConnection.Reconnecting) {
            Spacer(Modifier.height(8.dp))
            Text(
                text = "Reconnecting…",
                style = MaterialTheme.typography.bodySmall,
                color = MaterialTheme.colorScheme.onSurfaceVariant,
            )
        }

        if (state.playback.error != null) {
            Spacer(Modifier.height(8.dp))
            Text(
                text = state.playback.error.toUserMessage(),
                style = MaterialTheme.typography.bodySmall,
                color = MaterialTheme.colorScheme.error,
            )
        }

        Spacer(Modifier.height(12.dp))

        if (state.isOrganizer) {
            OutlinedButton(onClick = onEnd, modifier = Modifier.fillMaxWidth().height(48.dp)) {
                Text("End the viewing")
            }
        }
    }
}

@Composable
private fun SelectionSummary(state: ViewingUiState) {
    Card(modifier = Modifier.fillMaxWidth()) {
        Column(modifier = Modifier.padding(16.dp)) {
            Text(text = "Selected film", style = MaterialTheme.typography.titleMedium)
            Spacer(Modifier.height(4.dp))
            Text(
                text = state.selectionTitle
                    ?: state.selectionContentId
                    ?: "No film selected",
                style = MaterialTheme.typography.bodyLarge,
            )
        }
    }
}

@Composable
private fun SessionControls(
    state: ViewingUiState,
    onPay: () -> Unit,
    onStart: () -> Unit,
    onEnd: () -> Unit,
    onJoin: () -> Unit,
    onReset: () -> Unit,
) {
    val session = state.session ?: return
    Column {
        Text(
            text = "Session ${session.status.toLabel()}",
            style = MaterialTheme.typography.titleMedium,
        )
        Spacer(Modifier.height(4.dp))
        Text(
            text = "Step: ${state.step.toLabel()}",
            style = MaterialTheme.typography.bodyMedium,
            color = MaterialTheme.colorScheme.onSurfaceVariant,
        )
        if (state.payment != null) {
            Spacer(Modifier.height(4.dp))
            Text(
                text = "Payment: ${state.payment.status.toLabel()}",
                style = MaterialTheme.typography.bodySmall,
                color = MaterialTheme.colorScheme.onSurfaceVariant,
            )
        }

        Spacer(Modifier.height(16.dp))

        when {
            state.isOrganizer -> OrganizerActions(state, onPay, onStart, onEnd, onReset)
            session.status == SessionStatus.Active && !state.isJoined ->
                Button(onClick = onJoin, modifier = Modifier.fillMaxWidth().height(48.dp)) {
                    Text("Join the viewing")
                }

            else -> Text(
                text = "Waiting for the organiser.",
                style = MaterialTheme.typography.bodyMedium,
                color = MaterialTheme.colorScheme.onSurfaceVariant,
                textAlign = TextAlign.Center,
                modifier = Modifier.fillMaxWidth(),
            )
        }
    }
}

@Composable
private fun OrganizerActions(
    state: ViewingUiState,
    onPay: () -> Unit,
    onStart: () -> Unit,
    onEnd: () -> Unit,
    onReset: () -> Unit,
) {
    Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
        when (state.session?.status) {
            SessionStatus.PendingPayment -> {
                Button(onClick = onPay, modifier = Modifier.fillMaxWidth().height(48.dp)) {
                    Text("Pay and confirm")
                }
            }

            SessionStatus.Ready -> {
                Button(onClick = onStart, modifier = Modifier.fillMaxWidth().height(48.dp)) {
                    Text("Start the viewing")
                }
            }

            SessionStatus.Active -> {
                OutlinedButton(onClick = onEnd, modifier = Modifier.fillMaxWidth().height(48.dp)) {
                    Text("End the viewing")
                }
            }

            SessionStatus.Ended, SessionStatus.Cancelled, SessionStatus.Expired -> {
                Text(
                    text = "This session is over.",
                    style = MaterialTheme.typography.bodyMedium,
                    color = MaterialTheme.colorScheme.onSurfaceVariant,
                )
                OutlinedButton(onClick = onReset, modifier = Modifier.fillMaxWidth().height(48.dp)) {
                    Text("Start a new session")
                }
            }

            SessionStatus.Unknown, null -> Unit
        }
    }
}

private fun SessionStatus.toLabel(): String = when (this) {
    SessionStatus.PendingPayment -> "waiting for payment"
    SessionStatus.Ready -> "ready to start"
    SessionStatus.Active -> "in progress"
    SessionStatus.Ended -> "ended"
    SessionStatus.Cancelled -> "cancelled"
    SessionStatus.Expired -> "expired"
    SessionStatus.Unknown -> "unknown"
}

private fun PaymentStatus.toLabel(): String = when (this) {
    PaymentStatus.Pending -> "pending"
    PaymentStatus.Paid -> "paid"
    PaymentStatus.Failed -> "failed"
    PaymentStatus.Cancelled -> "cancelled"
    PaymentStatus.Refunded -> "refunded"
    PaymentStatus.Unknown -> "unknown"
}

private fun WatchStep.toLabel(): String = when (this) {
    WatchStep.Preparing -> "preparing"
    WatchStep.Paying -> "paying"
    WatchStep.Confirming -> "confirming the payment"
    WatchStep.Ready -> "ready"
    WatchStep.Watching -> "watching"
    WatchStep.Finished -> "finished"
}
