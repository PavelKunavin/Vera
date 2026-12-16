package com.vera.feature.auth.domain

/** The authenticated user as exposed by the backend identity module. */
data class User(
    val id: String,
    val email: String,
    val role: UserRole,
    val createdAt: String,
    val updatedAt: String,
) {
    /** True when the account may use administrative features (catalog management). */
    val isAdmin: Boolean get() = role.isAdmin
}
