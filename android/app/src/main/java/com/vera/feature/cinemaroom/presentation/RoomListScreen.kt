package com.vera.feature.cinemaroom.presentation

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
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
import com.vera.feature.cinemaroom.domain.CinemaRoomSummary
import com.vera.feature.cinemaroom.domain.RoomRole

/**
 * The main authenticated screen: the signed-in account's cinema rooms. It renders
 * exactly one of the loading, empty, list or error states. It is stateless — all
 * data comes from [state] and every interaction is reported through callbacks.
 */
@Composable
fun RoomListScreen(
    state: CinemaRoomUiState.RoomList,
    onOpenRoom: (String) -> Unit,
    onCreateRoom: () -> Unit,
    onRetry: () -> Unit,
    onSignOut: () -> Unit,
    onOpenAdmin: (() -> Unit)? = null,
    modifier: Modifier = Modifier,
) {
    Column(modifier = modifier.padding(24.dp)) {
        Spacer(Modifier.height(8.dp))
        Text(
            text = "Your cinema rooms",
            style = MaterialTheme.typography.headlineSmall,
            fontWeight = FontWeight.SemiBold,
        )
        Spacer(Modifier.height(4.dp))
        Text(
            text = "Rooms you belong to. Open one to see who is in it.",
            style = MaterialTheme.typography.bodyMedium,
            color = MaterialTheme.colorScheme.onSurfaceVariant,
        )

        if (onOpenAdmin != null) {
            Spacer(Modifier.height(12.dp))
            OutlinedButton(onClick = onOpenAdmin) { Text("Manage films (admin)") }
        }

        Spacer(Modifier.height(24.dp))

        Box(modifier = Modifier.weight(1f).fillMaxWidth()) {
            when {
                state.isLoading -> CenteredMessage("Loading your rooms…", showProgress = true)

                state.error != null -> ErrorState(
                    message = state.error.toUserMessage(),
                    onRetry = onRetry,
                )

                state.isEmpty -> EmptyRoomsState(onCreateRoom = onCreateRoom)

                else -> LazyColumn(
                    modifier = Modifier.fillMaxSize(),
                    verticalArrangement = Arrangement.spacedBy(12.dp),
                ) {
                    items(state.rooms, key = { it.id }) { room ->
                        RoomRow(room = room, onClick = { onOpenRoom(room.id) })
                    }
                }
            }
        }

        Spacer(Modifier.height(16.dp))

        if (!state.isLoading && state.error == null && !state.isEmpty) {
            Button(onClick = onCreateRoom, modifier = Modifier.fillMaxWidth().height(52.dp)) {
                Text("Create a cinema room")
            }
            Spacer(Modifier.height(4.dp))
        }

        TextButton(onClick = onSignOut, modifier = Modifier.fillMaxWidth()) {
            Text("Sign out")
        }
    }
}

@Composable
private fun RoomRow(room: CinemaRoomSummary, onClick: () -> Unit) {
    Card(modifier = Modifier.fillMaxWidth().clickable(onClick = onClick)) {
        Column(modifier = Modifier.padding(16.dp)) {
            Text(text = room.name, style = MaterialTheme.typography.titleMedium)
            Spacer(Modifier.height(4.dp))
            Text(
                text = room.role.toLabel(),
                style = MaterialTheme.typography.bodySmall,
                color = MaterialTheme.colorScheme.onSurfaceVariant,
            )
        }
    }
}

@Composable
private fun EmptyRoomsState(onCreateRoom: () -> Unit) {
    CenteredColumn {
        Text(
            text = "No cinema rooms yet",
            style = MaterialTheme.typography.titleMedium,
            textAlign = TextAlign.Center,
        )
        Spacer(Modifier.height(8.dp))
        Text(
            text = "Create your first cinema room to start watching together.",
            style = MaterialTheme.typography.bodyMedium,
            color = MaterialTheme.colorScheme.onSurfaceVariant,
            textAlign = TextAlign.Center,
        )
        Spacer(Modifier.height(20.dp))
        Button(onClick = onCreateRoom) { Text("Create your first cinema room") }
    }
}

@Composable
private fun ErrorState(message: String, onRetry: () -> Unit) {
    CenteredColumn {
        Text(
            text = "Could not load your cinema rooms",
            style = MaterialTheme.typography.titleMedium,
            textAlign = TextAlign.Center,
        )
        Spacer(Modifier.height(8.dp))
        Text(
            text = message,
            style = MaterialTheme.typography.bodyMedium,
            color = MaterialTheme.colorScheme.onSurfaceVariant,
            textAlign = TextAlign.Center,
        )
        Spacer(Modifier.height(20.dp))
        OutlinedButton(onClick = onRetry) { Text("Try again") }
    }
}

@Composable
private fun CenteredMessage(text: String, showProgress: Boolean) {
    CenteredColumn {
        if (showProgress) {
            CircularProgressIndicator()
            Spacer(Modifier.height(16.dp))
        }
        Text(
            text = text,
            style = MaterialTheme.typography.bodyMedium,
            color = MaterialTheme.colorScheme.onSurfaceVariant,
            textAlign = TextAlign.Center,
        )
    }
}

@Composable
private fun CenteredColumn(content: @Composable () -> Unit) {
    Box(modifier = Modifier.fillMaxSize().verticalScroll(rememberScrollState()), contentAlignment = Alignment.Center) {
        Column(
            modifier = Modifier.fillMaxWidth().widthIn(max = 420.dp),
            horizontalAlignment = Alignment.CenterHorizontally,
        ) {
            content()
        }
    }
}

/** A short, user-facing label for a role returned by the backend. */
internal fun RoomRole.toLabel(): String = when (this) {
    RoomRole.Owner -> "Owner"
    RoomRole.Member -> "Member"
    RoomRole.FilmManager -> "Film manager"
    RoomRole.Unknown -> "Member"
}
