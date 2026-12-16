package com.vera.feature.auth.domain

/**
 * Sink for transport-failure diagnostics.
 *
 * It is a port defined in the domain so the data layer can report a network
 * failure without depending on `android.util.Log` (which is unavailable in JVM
 * unit tests). The default is [NoOp]; the Android composition root supplies a
 * debug-build implementation that writes to Logcat. Implementations must never
 * emit credentials, tokens, authorization headers or request/response bodies.
 */
fun interface NetworkDiagnostics {

    /**
     * Records a transport failure. [diagnostic] is the safe classification and
     * [cause] is the original exception (usually an `IOException`), provided so
     * a debug build can add its type/stack trace.
     */
    fun log(diagnostic: NetworkDiagnostic, cause: Throwable?)

    companion object {
        /** A sink that records nothing. Used in tests and non-debug wiring. */
        val NoOp = NetworkDiagnostics { _, _ -> }
    }
}
