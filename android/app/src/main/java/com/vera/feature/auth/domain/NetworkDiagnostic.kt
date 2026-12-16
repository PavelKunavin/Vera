package com.vera.feature.auth.domain

import java.io.IOException
import java.net.ConnectException
import java.net.SocketTimeoutException
import java.net.UnknownHostException
import java.net.UnknownServiceException

/**
 * Stable categories for a transport failure. They let a debug build (and a
 * reader of a log or a screenshot) tell a cleartext-policy rejection apart from
 * a refused connection, a timeout or a DNS failure without inspecting raw
 * exception text.
 */
enum class NetworkFailureKind {
    /** Android's network security policy blocked the cleartext request. */
    CleartextBlocked,

    /** The TCP connection was actively refused (nothing is listening). */
    ConnectionRefused,

    /** The connection or read timed out before a response arrived. */
    Timeout,

    /** The host name could not be resolved. */
    DnsFailure,

    /** Any other transport failure. */
    Unknown,
}

/**
 * A safe, non-sensitive classification of a transport failure.
 *
 * It deliberately carries only the exception's *type* and a fixed, generic
 * description. It never contains credentials, tokens, authorization headers or
 * request/response bodies, so it is safe to log and to show in a debug build.
 */
data class NetworkDiagnostic(
    val kind: NetworkFailureKind,
    val exceptionType: String,
    val detail: String,
) {
    companion object {

        /**
         * Classifies [cause] (the original transport exception, usually an
         * [IOException]) into a [NetworkDiagnostic]. A null or unrecognised
         * cause yields [NetworkFailureKind.Unknown].
         */
        fun from(cause: Throwable?): NetworkDiagnostic {
            val type = cause?.javaClass?.simpleName ?: "none"
            return when (cause) {
                is UnknownServiceException ->
                    if (cause.message?.contains("CLEARTEXT", ignoreCase = true) == true) {
                        NetworkDiagnostic(
                            kind = NetworkFailureKind.CleartextBlocked,
                            exceptionType = type,
                            detail = "the request was blocked by the app's network security policy " +
                                "(cleartext HTTP is not permitted for this host)",
                        )
                    } else {
                        NetworkDiagnostic(
                            kind = NetworkFailureKind.Unknown,
                            exceptionType = type,
                            detail = "the connection used an unsupported service",
                        )
                    }

                is ConnectException -> NetworkDiagnostic(
                    kind = NetworkFailureKind.ConnectionRefused,
                    exceptionType = type,
                    detail = "the server refused the connection " +
                        "(nothing appears to be listening on this host and port)",
                )

                is SocketTimeoutException -> NetworkDiagnostic(
                    kind = NetworkFailureKind.Timeout,
                    exceptionType = type,
                    detail = "the connection or read timed out before a response was received",
                )

                is UnknownHostException -> NetworkDiagnostic(
                    kind = NetworkFailureKind.DnsFailure,
                    exceptionType = type,
                    detail = "the host name could not be resolved",
                )

                else -> NetworkDiagnostic(
                    kind = NetworkFailureKind.Unknown,
                    exceptionType = type,
                    detail = if (cause is IOException) {
                        "an unexpected transport failure occurred"
                    } else {
                        "no transport cause was recorded"
                    },
                )
            }
        }
    }
}
