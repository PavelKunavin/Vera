package com.vera.app

import android.content.ClipData
import android.content.ClipboardManager
import android.content.Context
import android.os.Bundle
import androidx.activity.ComponentActivity
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.safeDrawingPadding
import androidx.compose.material3.Surface
import androidx.compose.ui.Modifier
import androidx.lifecycle.ViewModelProvider
import androidx.lifecycle.viewmodel.initializer
import androidx.lifecycle.viewmodel.viewModelFactory
import com.vera.BuildConfig
import com.vera.core.designsystem.VeraTheme
import com.vera.feature.auth.presentation.AuthViewModel
import com.vera.feature.catalog.presentation.AdminCatalogViewModel
import com.vera.feature.catalog.presentation.CatalogViewModel
import com.vera.feature.cinemaroom.presentation.CinemaRoomViewModel
import com.vera.feature.viewing.presentation.ViewingViewModel

/**
 * Single-activity host. It enables edge-to-edge drawing and applies the theme
 * and system insets once, then hosts the auth feature. Every screen inside is a
 * composable driven by the ViewModel state.
 */
class MainActivity : ComponentActivity() {

    override fun onCreate(savedInstanceState: Bundle?) {
        enableEdgeToEdge()
        super.onCreate(savedInstanceState)

        val app = application as VeraApplication
        val factory = viewModelFactory {
            initializer { AuthViewModel(repository = app.authRepository) }
            initializer {
                CinemaRoomViewModel(
                    repository = app.cinemaRoomRepository,
                    catalogRepository = app.catalogRepository,
                )
            }
        }
        val authViewModel = ViewModelProvider(this, factory)[AuthViewModel::class.java]
        val cinemaRoomViewModel = ViewModelProvider(this, factory)[CinemaRoomViewModel::class.java]

        // The admin/catalog/viewing ViewModels are created on demand (only when
        // their screens are opened), each bound to its repository. Each needs its
        // own factory because viewModelFactory has a single-receiver overload.
        val adminCatalogFactory = viewModelFactory {
            initializer {
                AdminCatalogViewModel(
                    repository = app.adminCatalogRepository,
                    mediaRepository = app.mediaRepository,
                )
            }
        }
        val catalogFactory = viewModelFactory {
            initializer { CatalogViewModel(repository = app.catalogRepository) }
        }
        val viewingFactory = viewModelFactory {
            initializer {
                ViewingViewModel(
                    repository = app.viewingRepository,
                    playbackRepository = app.playbackRepository,
                    playbackRealtime = app.playbackRealtimeSource,
                    catalogRepository = app.catalogRepository,
                )
            }
        }

        // AUTH-TRACE: debug-only action that copies the on-device diagnostic
        // journal to the clipboard. Remove together with AuthTrace.
        val copyDiagnostics: (() -> Unit)? = if (BuildConfig.DEBUG) {
            {
                val journal = app.authTraceJournalReader.readJournal()
                val clipboard = getSystemService(Context.CLIPBOARD_SERVICE) as ClipboardManager
                clipboard.setPrimaryClip(ClipData.newPlainText("Vera auth trace", journal))
            }
        } else {
            null
        }

        setContent {
            VeraTheme {
                Surface(modifier = Modifier.fillMaxSize()) {
                    VeraApp(
                        authViewModel = authViewModel,
                        cinemaRoomViewModel = cinemaRoomViewModel,
                        adminCatalogViewModelFactory = adminCatalogFactory,
                        catalogViewModelFactory = catalogFactory,
                        viewingViewModelFactory = viewingFactory,
                        modifier = Modifier
                            .fillMaxSize()
                            .safeDrawingPadding(),
                        onCopyDiagnostics = copyDiagnostics,
                    )
                }
            }
        }
    }
}
