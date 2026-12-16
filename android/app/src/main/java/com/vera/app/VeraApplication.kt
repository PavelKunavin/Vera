package com.vera.app

import android.app.Application
import com.vera.BuildConfig
import com.vera.core.network.AuthTrace
import com.vera.core.network.AuthTraceJournalReader
import com.vera.core.network.CompositeAuthTraceSink
import com.vera.core.network.FileAuthTraceSink
import com.vera.core.network.HttpClient
import com.vera.core.network.LogcatAuthTraceSink
import com.vera.core.network.LogcatNetworkDiagnostics
import com.vera.core.realtime.OkHttpRealtimeClient
import com.vera.core.realtime.RealtimeClient
import com.vera.feature.auth.data.DefaultAuthRepository
import com.vera.feature.auth.data.HttpAuthRemoteDataSource
import com.vera.feature.auth.data.KeystoreAuthTokenStorage
import com.vera.feature.auth.domain.AuthRepository
import com.vera.feature.auth.domain.AuthTokenStorage
import com.vera.feature.catalog.data.DefaultAdminCatalogRepository
import com.vera.feature.catalog.data.DefaultCatalogRepository
import com.vera.feature.catalog.data.DefaultMediaRepository
import com.vera.feature.catalog.data.HttpCatalogRemoteDataSource
import com.vera.feature.catalog.data.HttpMediaRemoteDataSource
import com.vera.feature.catalog.domain.AdminCatalogRepository
import com.vera.feature.catalog.domain.CatalogRepository
import com.vera.feature.catalog.domain.MediaRepository
import com.vera.feature.cinemaroom.data.DefaultCinemaRoomRepository
import com.vera.feature.cinemaroom.data.HttpCinemaRoomRemoteDataSource
import com.vera.feature.cinemaroom.data.HttpRoomRealtimeSource
import com.vera.feature.cinemaroom.domain.CinemaRoomRepository
import com.vera.feature.viewing.data.DefaultPlaybackRepository
import com.vera.feature.viewing.data.DefaultViewingRepository
import com.vera.feature.viewing.data.HttpPlaybackRealtimeSource
import com.vera.feature.viewing.data.HttpPlaybackRemoteDataSource
import com.vera.feature.viewing.data.HttpViewingRemoteDataSource
import com.vera.feature.viewing.domain.PlaybackRepository
import com.vera.feature.viewing.domain.ViewingRepository
import com.google.gson.Gson
import java.io.File

/**
 * Manual composition root.
 *
 * Following the architecture decision, there is no DI framework at this stage:
 * dependencies are created once here and provided to the UI. The graph is small
 * and explicit, which is enough until a measured need appears.
 */
class VeraApplication : Application() {

    override fun onCreate() {
        super.onCreate()
        // AUTH-TRACE: enable the temporary tracer for the auth investigation. It
        // writes to both Logcat and an on-device file so the journal can be copied
        // without Logcat. Remove with AuthTrace / the trace sinks.
        val fileSink = FileAuthTraceSink(File(filesDir, FileAuthTraceSink.DEFAULT_FILE_NAME))
        AuthTrace.install(CompositeAuthTraceSink(LogcatAuthTraceSink(), fileSink))
    }

    /**
     * AUTH-TRACE: read access to the on-device journal, used by the debug-only
     * "copy diagnostic journal" button. Remove with [AuthTrace].
     */
    val authTraceJournalReader: AuthTraceJournalReader
        get() = AuthTrace as AuthTraceJournalReader

    /** Lazily-built singletons shared across the app. */
    val authRepository: AuthRepository by lazy {
        DefaultAuthRepository(
            remote = HttpAuthRemoteDataSource(http = sharedHttpClient, gson = gson),
            tokenStorage = authTokenStorage,
            diagnostics = LogcatNetworkDiagnostics(),
        )
    }

    /**
     * The cinema room repository reuses the same [HttpClient] instance (and thus
     * the same OkHttp pool and timeouts) and the same encrypted token store as the
     * auth feature, so there is one HTTP client and one session across the app.
     * The realtime source gives it live selection updates over the room channel.
     */
    val cinemaRoomRepository: CinemaRoomRepository by lazy {
        DefaultCinemaRoomRepository(
            remote = HttpCinemaRoomRemoteDataSource(http = sharedHttpClient, gson = gson),
            tokenStorage = authTokenStorage,
            realtimeSource = HttpRoomRealtimeSource(realtime = realtimeClient, tokenStorage = authTokenStorage),
        )
    }

    /** The public catalog: browsing and picking are unauthenticated on the backend. */
    val catalogRepository: CatalogRepository by lazy {
        DefaultCatalogRepository(remote = HttpCatalogRemoteDataSource(http = sharedHttpClient, gson = gson))
    }

    /** The administrative catalog: every call requires an administrator session. */
    val adminCatalogRepository: AdminCatalogRepository by lazy {
        DefaultAdminCatalogRepository(
            remote = HttpCatalogRemoteDataSource(http = sharedHttpClient, gson = gson),
            tokenStorage = authTokenStorage,
        )
    }

    /**
     * Media uploads for the administrator's film form. It reuses the same HTTP
     * client and encrypted token store; uploads stream from the picked file, so a
     * large video is never buffered in memory.
     */
    val mediaRepository: MediaRepository by lazy {
        DefaultMediaRepository(
            remote = HttpMediaRemoteDataSource(http = sharedHttpClient, gson = gson),
            tokenStorage = authTokenStorage,
        )
    }

    /** The viewing + billing (payment simulator) repository for the watch flow. */
    val viewingRepository: ViewingRepository by lazy {
        DefaultViewingRepository(
            remote = HttpViewingRemoteDataSource(http = sharedHttpClient, gson = gson),
            tokenStorage = authTokenStorage,
        )
    }

    /**
     * The playback repository: the server-authoritative snapshot and the
     * play/pause/seek commands, plus the authenticated video URL. The video URL is
     * built here because the composition root owns the base URL; the repository
     * never hard-codes the backend location.
     */
    val playbackRepository: PlaybackRepository by lazy {
        DefaultPlaybackRepository(
            remote = HttpPlaybackRemoteDataSource(http = sharedHttpClient, gson = gson),
            tokenStorage = authTokenStorage,
            videoUrl = { sessionId -> sharedHttpClient.absoluteUrl("/viewing-sessions/$sessionId/video") },
        )
    }

    /** The realtime playback channel for a watching session. */
    val playbackRealtimeSource: HttpPlaybackRealtimeSource by lazy {
        HttpPlaybackRealtimeSource(
            realtime = realtimeClient,
            tokenStorage = authTokenStorage,
            gson = gson,
        )
    }

    private val realtimeClient: RealtimeClient by lazy {
        OkHttpRealtimeClient(http = sharedHttpClient, gson = gson)
    }

    private val sharedHttpClient: HttpClient by lazy {
        HttpClient(baseUrl = BuildConfig.BASE_URL)
    }

    private val gson: Gson by lazy { Gson() }

    private val authTokenStorage: AuthTokenStorage by lazy {
        KeystoreAuthTokenStorage(this)
    }
}
