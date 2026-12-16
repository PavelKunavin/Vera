package com.vera.app

import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.lifecycle.ViewModelProvider
import androidx.lifecycle.viewmodel.compose.viewModel
import com.vera.feature.auth.domain.User
import com.vera.feature.catalog.domain.CatalogItem
import com.vera.feature.catalog.presentation.AdminCatalogRoot
import com.vera.feature.catalog.presentation.AdminCatalogViewModel
import com.vera.feature.catalog.presentation.CatalogRoot
import com.vera.feature.catalog.presentation.CatalogViewModel
import com.vera.feature.cinemaroom.presentation.CinemaRoomRoot
import com.vera.feature.cinemaroom.presentation.CinemaRoomViewModel
import com.vera.feature.viewing.presentation.ViewingRoot
import com.vera.feature.viewing.presentation.ViewingViewModel

/**
 * The signed-in area of the app. It hosts the small amount of navigation the
 * features need without a navigation framework: the cinema rooms are the home
 * destination, and the catalog picker, the administrator's film section and the
 * viewing flow are opened over it.
 *
 * The catalog picker is deliberately an *overlay* on the room: the room's
 * ViewModel owns the selection, and the picker only reports a chosen item back, so
 * the catalog feature stays independent of cinema rooms (as its backend module
 * is). While a session is being set up or watched, the room screen is replaced by
 * the viewing flow.
 */
private sealed interface SignedInDestination {
    /** The room list, and the room currently open inside it (managed by its VM). */
    data object Rooms : SignedInDestination

    /** The administrator's film-management section. */
    data object AdminCatalog : SignedInDestination

    /** The viewing + billing flow for a room. */
    data class Viewing(val roomId: String) : SignedInDestination
}

@Composable
fun SignedInScreen(
    user: User,
    cinemaRoomViewModel: CinemaRoomViewModel,
    adminCatalogViewModelFactory: ViewModelProvider.Factory,
    catalogViewModelFactory: ViewModelProvider.Factory,
    viewingViewModelFactory: ViewModelProvider.Factory,
    modifier: Modifier = Modifier,
    onSignOut: () -> Unit,
) {
    // A destination stack is more than this stage needs; one "current screen"
    // plus one "picker overlay" is enough and keeps state trivial to reason about.
    var destination by remember { mutableStateOf<SignedInDestination>(SignedInDestination.Rooms) }
    var pickerRoomId by remember { mutableStateOf<String?>(null) }
    var viewingRoom by remember { mutableStateOf<ViewingArgs?>(null) }

    val pickerVisible = pickerRoomId != null

    when (val dest = destination) {
        SignedInDestination.Rooms ->
            if (viewingRoom != null) {
                val args = viewingRoom!!
                val vm: ViewingViewModel = viewModel(key = "viewing-${args.roomId}", factory = viewingViewModelFactory)
                ViewingRoot(
                    viewModel = vm,
                    roomId = args.roomId,
                    currentUserId = user.id,
                    selectionContentId = args.selectionContentId,
                    selectionVersion = args.selectionVersion,
                    territory = args.territory,
                    onBack = { viewingRoom = null },
                    onSessionExpired = onSignOut,
                    modifier = modifier,
                )
            } else {
                CinemaRoomRoot(
                    viewModel = cinemaRoomViewModel,
                    currentUserId = user.id,
                    modifier = modifier,
                    onSessionExpired = onSignOut,
                    onSignOut = onSignOut,
                    isAdmin = user.isAdmin,
                    onOpenAdmin = { destination = SignedInDestination.AdminCatalog },
                    onOpenSessions = { roomId, selectionContentId, selectionVersion ->
                        viewingRoom = ViewingArgs(
                            roomId = roomId,
                            selectionContentId = selectionContentId,
                            selectionVersion = selectionVersion,
                            territory = DEFAULT_TERRITORY,
                        )
                    },
                    onOpenPicker = { roomId -> pickerRoomId = roomId },
                )
            }

        SignedInDestination.AdminCatalog -> {
            val vm: AdminCatalogViewModel = viewModel(factory = adminCatalogViewModelFactory)
            AdminCatalogRoot(
                viewModel = vm,
                onClose = {
                    destination = SignedInDestination.Rooms
                    cinemaRoomViewModel.loadRooms()
                },
                onSessionExpired = onSignOut,
                modifier = modifier,
            )
        }

        is SignedInDestination.Viewing -> Unit
    }

    if (pickerVisible) {
        val vm: CatalogViewModel = viewModel(factory = catalogViewModelFactory)
        CatalogRoot(
            viewModel = vm,
            isPicking = true,
            onClose = { pickerRoomId = null },
            onPicked = { item: CatalogItem ->
                pickerRoomId = null
                cinemaRoomViewModel.selectContent(item.id)
                cinemaRoomViewModel.cancelPicking()
            },
            modifier = modifier,
        )
    }
}

/** The arguments needed to open the viewing flow for a room. */
private data class ViewingArgs(
    val roomId: String,
    val selectionContentId: String?,
    val selectionVersion: Long,
    val territory: String,
)

/** Default territory assumed when the app has no better source yet. */
private const val DEFAULT_TERRITORY = "US"
