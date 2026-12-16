package com.vera.app

import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.lifecycle.ViewModelProvider
import com.vera.feature.auth.presentation.AuthRoot
import com.vera.feature.auth.presentation.AuthViewModel
import com.vera.feature.cinemaroom.presentation.CinemaRoomViewModel

/**
 * The application's top-level navigation.
 *
 * It has exactly two destinations, chosen by whether a valid session exists:
 *  - signed out (or still restoring): the auth feature (login / register);
 *  - signed in: the signed-in area (cinema rooms being the home destination).
 *
 * There is no navigation framework: the destination is a pure function of the
 * auth state, which keeps the single guaranteed entry point and prevents a
 * signed-out user from ever reaching a protected screen. The auth state and token
 * lifecycle stay entirely owned by [AuthViewModel]; the other features only react
 * to it.
 */
@Composable
fun VeraApp(
    authViewModel: AuthViewModel,
    cinemaRoomViewModel: CinemaRoomViewModel,
    adminCatalogViewModelFactory: ViewModelProvider.Factory,
    catalogViewModelFactory: ViewModelProvider.Factory,
    viewingViewModelFactory: ViewModelProvider.Factory,
    modifier: Modifier = Modifier,
    onCopyDiagnostics: (() -> Unit)? = null,
) {
    AuthRoot(
        viewModel = authViewModel,
        modifier = modifier,
        onCopyDiagnostics = onCopyDiagnostics,
        signedInContent = { user ->
            SignedInScreen(
                user = user,
                cinemaRoomViewModel = cinemaRoomViewModel,
                adminCatalogViewModelFactory = adminCatalogViewModelFactory,
                catalogViewModelFactory = catalogViewModelFactory,
                viewingViewModelFactory = viewingViewModelFactory,
                modifier = modifier,
                // A rejected/absent session inside the signed-in area returns to
                // the auth flow, which clears the token and shows sign-in.
                onSignOut = authViewModel::logout,
            )
        },
    )
}
