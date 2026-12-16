package com.vera.feature.cinemaroom.presentation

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
import com.vera.feature.cinemaroom.domain.CinemaRoomDetails
import com.vera.feature.cinemaroom.domain.RoomMember

/**
 * The single-room screen: the room's name, owner and members, the current film
 * selection, and (for the owner) the tools to change it. It renders
 * loading/error/content states and never shows server internals. It is stateless.
 *
 * A cinema room is a durable space, not a viewing session; the film selection is
 * the durable choice of what the room watches next, which realtime keeps in sync
 * for every member.
 */
@Composable
fun RoomDetailsScreen(
    state: CinemaRoomUiState.RoomDetailsState,
    currentUserId: String,
    onBack: () -> Unit,
    onRetry: () -> Unit,
    onStartPicking: () -> Unit,
    onClearSelection: () -> Unit,
    onOpenSessions: () -> Unit,
    onStartPickingFilmManager: () -> Unit = {},
    onCancelPickingFilmManager: () -> Unit = {},
    onAssignFilmManager: (String) -> Unit = {},
    onRevokeFilmManager: (String) -> Unit = {},
    modifier: Modifier = Modifier,
) {
    Column(modifier = modifier.padding(24.dp)) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            TextButton(onClick = onBack) { Text("Back") }
        }

        Spacer(Modifier.height(8.dp))

        when {
            state.isLoading -> Box(modifier = Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
                CircularProgressIndicator()
            }

            state.error != null -> ErrorState(
                message = state.error.toUserMessage(),
                onRetry = onRetry,
            )

            state.details != null -> RoomDetailsContent(
                state = state,
                details = state.details,
                currentUserId = currentUserId,
                onStartPicking = onStartPicking,
                onClearSelection = onClearSelection,
                onOpenSessions = onOpenSessions,
                onStartPickingFilmManager = onStartPickingFilmManager,
                onCancelPickingFilmManager = onCancelPickingFilmManager,
                onAssignFilmManager = onAssignFilmManager,
                onRevokeFilmManager = onRevokeFilmManager,
            )
        }
    }
}

@Composable
private fun RoomDetailsContent(
    state: CinemaRoomUiState.RoomDetailsState,
    details: CinemaRoomDetails,
    currentUserId: String,
    onStartPicking: () -> Unit,
    onClearSelection: () -> Unit,
    onOpenSessions: () -> Unit,
    onStartPickingFilmManager: () -> Unit,
    onCancelPickingFilmManager: () -> Unit,
    onAssignFilmManager: (String) -> Unit,
    onRevokeFilmManager: (String) -> Unit,
) {
    Column(modifier = Modifier.fillMaxSize()) {
        Text(
            text = details.name,
            style = MaterialTheme.typography.headlineSmall,
            fontWeight = FontWeight.SemiBold,
        )
        Spacer(Modifier.height(4.dp))

        val myRole = details.members.firstOrNull { it.accountId == currentUserId }?.role
        Text(
            text = if (myRole != null) "Your role: ${myRole.toLabel()}" else "You are a member of this room",
            style = MaterialTheme.typography.bodyMedium,
            color = MaterialTheme.colorScheme.onSurfaceVariant,
        )
        Spacer(Modifier.height(4.dp))
        Text(
            text = if (details.ownerId == currentUserId) "You own this room" else "Owner: ${shortId(details.ownerId)}",
            style = MaterialTheme.typography.bodySmall,
            color = MaterialTheme.colorScheme.onSurfaceVariant,
        )

        Spacer(Modifier.height(16.dp))

        SelectionSection(
            state = state,
            canSelect = state.canSelect,
            onStartPicking = onStartPicking,
            onClearSelection = onClearSelection,
        )

        if (state.canManageFilmManager) {
            Spacer(Modifier.height(16.dp))
            FilmManagerSection(
                state = state,
                onStartPicking = onStartPickingFilmManager,
                onCancelPicking = onCancelPickingFilmManager,
                onAssign = onAssignFilmManager,
                onRevoke = onRevokeFilmManager,
            )
        }

        Spacer(Modifier.height(16.dp))

        Button(onClick = onOpenSessions, modifier = Modifier.fillMaxWidth().height(48.dp)) {
            Text("Viewing sessions")
        }

        Spacer(Modifier.height(24.dp))

        Text(
            text = "Members (${details.members.size})",
            style = MaterialTheme.typography.titleMedium,
        )
        Spacer(Modifier.height(8.dp))

        LazyColumn(verticalArrangement = Arrangement.spacedBy(8.dp)) {
            items(details.members, key = { it.accountId }) { member ->
                MemberRow(member = member, isYou = member.accountId == currentUserId)
            }
        }
    }
}

@Composable
private fun SelectionSection(
    state: CinemaRoomUiState.RoomDetailsState,
    canSelect: Boolean,
    onStartPicking: () -> Unit,
    onClearSelection: () -> Unit,
) {
    Card(modifier = Modifier.fillMaxWidth()) {
        Column(modifier = Modifier.padding(16.dp)) {
            Text(
                text = "Now selected",
                style = MaterialTheme.typography.titleMedium,
            )
            Spacer(Modifier.height(4.dp))
            Text(
                text = when {
                    state.hasSelection -> state.selectionTitle ?: "Film ${shortId(state.selection.contentId!!)}"
                    else -> "No film selected yet"
                },
                style = MaterialTheme.typography.bodyLarge,
            )
            if (state.hasSelection) {
                Spacer(Modifier.height(2.dp))
                Text(
                    // The title is resolved from the public catalog; the version
                    // confirms the client is showing the latest selection.
                    text = "Selection version ${state.selection.version}",
                    style = MaterialTheme.typography.bodySmall,
                    color = MaterialTheme.colorScheme.onSurfaceVariant,
                )
            }

            if (state.selectionError != null) {
                Spacer(Modifier.height(8.dp))
                Text(
                    text = state.selectionError.toUserMessage(),
                    style = MaterialTheme.typography.bodyMedium,
                    color = MaterialTheme.colorScheme.error,
                )
            }

            if (canSelect) {
                Spacer(Modifier.height(12.dp))
                Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    Button(
                        onClick = onStartPicking,
                        enabled = !state.isSettingSelection,
                    ) {
                        Text(if (state.hasSelection) "Change film" else "Choose a film")
                    }
                    if (state.hasSelection) {
                        OutlinedButton(
                            onClick = onClearSelection,
                            enabled = !state.isSettingSelection,
                        ) {
                            Text("Clear")
                        }
                    }
                }
            }
        }
    }
}

/**
 * The owner-only film-manager delegation controls. The owner sees who currently
 * holds the role (and may revoke it) or may assign it to another member. A film
 * manager or a plain member never sees this section: [canManageFilmManager] is
 * owner-only, and the backend enforces the same rule.
 */
@Composable
private fun FilmManagerSection(
    state: CinemaRoomUiState.RoomDetailsState,
    onStartPicking: () -> Unit,
    onCancelPicking: () -> Unit,
    onAssign: (String) -> Unit,
    onRevoke: (String) -> Unit,
) {
    Card(modifier = Modifier.fillMaxWidth()) {
        Column(modifier = Modifier.padding(16.dp)) {
            Text(
                text = "Film manager",
                style = MaterialTheme.typography.titleMedium,
            )
            Spacer(Modifier.height(4.dp))

            val manager = state.filmManager
            Text(
                text = if (manager != null) {
                    manager.email ?: shortId(manager.accountId)
                } else {
                    "No film manager assigned"
                },
                style = MaterialTheme.typography.bodyLarge,
            )
            Spacer(Modifier.height(2.dp))
            Text(
                text = "A film manager can choose the room's film while no session is active.",
                style = MaterialTheme.typography.bodySmall,
                color = MaterialTheme.colorScheme.onSurfaceVariant,
            )

            if (state.filmManagerError != null) {
                Spacer(Modifier.height(8.dp))
                Text(
                    text = state.filmManagerError.toUserMessage(),
                    style = MaterialTheme.typography.bodyMedium,
                    color = MaterialTheme.colorScheme.error,
                )
            }

            Spacer(Modifier.height(12.dp))
            Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                if (state.isPickingFilmManager) {
                    OutlinedButton(onClick = onCancelPicking) {
                        Text("Cancel")
                    }
                } else {
                    Button(
                        onClick = onStartPicking,
                        enabled = !state.isManagingFilmManager && state.assignableMembers.isNotEmpty(),
                    ) {
                        Text("Assign a film manager")
                    }
                    if (manager != null) {
                        OutlinedButton(
                            onClick = { onRevoke(manager.accountId) },
                            enabled = !state.isManagingFilmManager,
                        ) {
                            Text("Revoke")
                        }
                    }
                }
            }

            if (state.isPickingFilmManager) {
                Spacer(Modifier.height(8.dp))
                if (state.assignableMembers.isEmpty()) {
                    Text(
                        text = "There is no other member to assign.",
                        style = MaterialTheme.typography.bodyMedium,
                        color = MaterialTheme.colorScheme.onSurfaceVariant,
                    )
                } else {
                    Text(
                        text = "Choose a member to become the film manager:",
                        style = MaterialTheme.typography.bodyMedium,
                    )
                    Spacer(Modifier.height(4.dp))
                    state.assignableMembers.forEach { member ->
                        TextButton(
                            onClick = { onAssign(member.accountId) },
                            enabled = !state.isManagingFilmManager,
                            modifier = Modifier.fillMaxWidth(),
                        ) {
                            Text(
                                text = member.email ?: shortId(member.accountId),
                                modifier = Modifier.fillMaxWidth(),
                                textAlign = TextAlign.Start,
                            )
                        }
                    }
                }
            }
        }
    }
}

@Composable
private fun MemberRow(member: RoomMember, isYou: Boolean) {
    Card(modifier = Modifier.fillMaxWidth()) {
        Column(modifier = Modifier.padding(16.dp)) {
            Text(
                text = if (isYou) "You" else (member.email ?: shortId(member.accountId)),
                style = MaterialTheme.typography.bodyLarge,
            )
            Spacer(Modifier.height(2.dp))
            Text(
                text = member.role.toLabel(),
                style = MaterialTheme.typography.bodySmall,
                color = MaterialTheme.colorScheme.onSurfaceVariant,
            )
        }
    }
}

/**
 * A fallback label for a member whose email the backend did not return (the
 * account directory is optional). The opaque account id is shortened so the row
 * stays readable; the email is preferred whenever it is present.
 */
internal fun shortId(accountId: String): String =
    if (accountId.length <= 8) accountId else accountId.take(8)

@Composable
private fun ErrorState(message: String, onRetry: () -> Unit) {
    Box(
        modifier = Modifier.fillMaxSize().verticalScroll(rememberScrollState()),
        contentAlignment = Alignment.Center,
    ) {
        Column(
            horizontalAlignment = Alignment.CenterHorizontally,
            modifier = Modifier.widthIn(max = 420.dp),
        ) {
            Text(
                text = "Could not open this cinema room",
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
}
