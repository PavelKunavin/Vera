package com.vera.feature.cinemaroom.presentation

import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.ui.Modifier
import androidx.lifecycle.compose.collectAsStateWithLifecycle

/**
 * Top-level entry for the cinema room feature: collects the ViewModel state and
 * shows exactly one destination for it. It is the only place that connects state
 * to UI, so navigation stays a pure function of [CinemaRoomUiState].
 *
 * The room list is loaded once when this composable first appears (the host shows
 * it only for a signed-in user), and reloaded after returning from a room or the
 * create form.
 */
@Composable
fun CinemaRoomRoot(
    viewModel: CinemaRoomViewModel,
    currentUserId: String,
    modifier: Modifier = Modifier,
    onSessionExpired: () -> Unit,
    onSignOut: () -> Unit,
    isAdmin: Boolean = false,
    onOpenAdmin: () -> Unit = {},
    onOpenSessions: (roomId: String, selectionContentId: String?, selectionVersion: Long) -> Unit = { _, _, _ -> },
    onOpenPicker: (roomId: String) -> Unit = {},
) {
    val state by viewModel.uiState.collectAsStateWithLifecycle()
    val sessionExpired by viewModel.sessionExpired.collectAsStateWithLifecycle()

    // A rejected/absent session hands control back to the auth flow, which owns
    // the token lifecycle. The feature never clears the token itself.
    LaunchedEffect(sessionExpired) {
        if (sessionExpired) onSessionExpired()
    }

    // Load the rooms the first time a signed-in user lands here.
    LaunchedEffect(Unit) {
        viewModel.loadRooms()
    }

    when (val s = state) {
        is CinemaRoomUiState.RoomList ->
            RoomListScreen(
                state = s,
                onOpenRoom = { roomId -> viewModel.openRoom(roomId, currentUserId) },
                onCreateRoom = viewModel::startCreate,
                onRetry = viewModel::loadRooms,
                onSignOut = onSignOut,
                onOpenAdmin = if (isAdmin) onOpenAdmin else null,
                modifier = modifier.fillMaxSize(),
            )

        is CinemaRoomUiState.Creating ->
            CreateRoomScreen(
                state = s,
                onNameChange = viewModel::onNameChanged,
                onSubmit = { viewModel.submitCreate(currentUserId) },
                onCancel = viewModel::cancelCreate,
                modifier = modifier.fillMaxSize(),
            )

        is CinemaRoomUiState.RoomDetailsState ->
            RoomDetailsScreen(
                state = s,
                currentUserId = currentUserId,
                onBack = viewModel::backToList,
                onRetry = { viewModel.openRoom(s.roomId, currentUserId) },
                onStartPicking = {
                    // The picker lives in the host so the catalog feature stays
                    // independent; the host calls selectContent back.
                    viewModel.startPicking()
                    onOpenPicker(s.roomId)
                },
                onClearSelection = { viewModel.selectContent(null) },
                onOpenSessions = { onOpenSessions(s.roomId, s.selection.contentId, s.selection.version) },
                onStartPickingFilmManager = viewModel::startPickingFilmManager,
                onCancelPickingFilmManager = viewModel::cancelPickingFilmManager,
                onAssignFilmManager = viewModel::assignFilmManager,
                onRevokeFilmManager = viewModel::revokeFilmManager,
                modifier = modifier.fillMaxSize(),
            )
    }
}
