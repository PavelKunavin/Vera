package com.vera.core.network.dto

import com.google.gson.annotations.SerializedName

/**
 * Wire DTOs for the backend identity API. They mirror the exact JSON the Go
 * backend sends (see backend/README.md and identity/httpapi). This is the only
 * place that knows field names; the domain models are mapped in the
 * AuthRemoteDataSource.
 */

data class AccountDto(
    @SerializedName("id") val id: String,
    @SerializedName("email") val email: String,
    @SerializedName("role") val role: String? = null,
    @SerializedName("createdAt") val createdAt: String,
    @SerializedName("updatedAt") val updatedAt: String,
)

/** Response of POST /auth/register and POST /auth/login. */
data class AuthSessionDto(
    @SerializedName("account") val account: AccountDto,
    @SerializedName("token") val token: String,
    @SerializedName("expiresAt") val expiresAt: String,
)

/** Request body shared by register and login. */
data class CredentialsDto(
    @SerializedName("email") val email: String,
    @SerializedName("password") val password: String,
)

/** Uniform error envelope: {"error":{"code":"...","message":"..."}}. */
data class ErrorEnvelopeDto(
    @SerializedName("error") val error: ErrorBodyDto?,
)

data class ErrorBodyDto(
    @SerializedName("code") val code: String?,
    @SerializedName("message") val message: String?,
)
