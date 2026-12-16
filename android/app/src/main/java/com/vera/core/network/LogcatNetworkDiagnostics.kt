package com.vera.core.network

import android.util.Log
import com.vera.BuildConfig
import com.vera.feature.auth.domain.NetworkDiagnostic
import com.vera.feature.auth.domain.NetworkDiagnostics

/**
 * Debug-build [NetworkDiagnostics] implementation that writes the transport
 * failure to Logcat.
 *
 * It logs only the exception *type*, the stable [NetworkDiagnostic.kind], and a
 * fixed, generic description, plus the exception's own stack trace. It never
 * logs credentials, tokens, authorization headers or request/response bodies.
 * In release builds it is a no-op, so nothing is emitted from a shipped app.
 */
class LogcatNetworkDiagnostics : NetworkDiagnostics {

    override fun log(diagnostic: NetworkDiagnostic, cause: Throwable?) {
        if (!BuildConfig.DEBUG) return

        Log.w(
            TAG,
            "auth transport failure: exception=${diagnostic.exceptionType} " +
                "kind=${diagnostic.kind} detail=${diagnostic.detail}",
            cause,
        )
    }

    private companion object {
        const val TAG = "VeraAuthNetwork"
    }
}
