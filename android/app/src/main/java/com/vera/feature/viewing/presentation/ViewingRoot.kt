package com.vera.feature.viewing.presentation

import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.ui.Modifier
import androidx.lifecycle.compose.collectAsStateWithLifecycle

/**
 * Top-level entry for the viewing + billing flow of one room. It loads the room's
 * sessions when it appears and returns control to the host when the session is
 * missing or rejected.
 */
@Composable
fun ViewingRoot(
    viewModel: ViewingViewModel,
    roomId: String,
    currentUserId: String,
    selectionContentId: String?,
    selectionVersion: Long,
    territory: String,
    onBack: () -> Unit,
    onSessionExpired: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val state by viewModel.uiState.collectAsStateWithLifecycle()
    val sessionExpired by viewModel.sessionExpired.collectAsStateWithLifecycle()

    LaunchedEffect(sessionExpired) {
        if (sessionExpired) onSessionExpired()
    }

    LaunchedEffect(roomId) {
        viewModel.load(
            roomId = roomId,
            currentUserId = currentUserId,
            selectionContentId = selectionContentId,
            selectionVersion = selectionVersion,
            territory = territory,
        )
    }

    ViewingScreen(
        state = state,
        onBack = onBack,
        onCreateSession = viewModel::createSession,
        onPay = viewModel::pay,
        onStart = viewModel::start,
        onEnd = viewModel::end,
        onJoin = viewModel::join,
        onReset = viewModel::reset,
        onPlay = viewModel::play,
        onPause = viewModel::pause,
        onSeek = viewModel::seek,
        modifier = modifier,
    )
}
