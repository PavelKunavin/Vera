package com.vera.feature.auth.domain

/**
 * The account's role as returned by the backend identity module.
 *
 * Roles are granted only through trusted, out-of-band means on the server (a
 * startup bootstrap of configured emails) — public registration always yields
 * [User]. [Unknown] exists only so an unrecognised future role from the server
 * does not crash parsing; the UI must treat it as the least privileged role and
 * never assume admin.
 */
enum class UserRole(val wire: String) {
    /** An ordinary account. */
    User("user"),

    /** An administrator; may manage the catalog. */
    Admin("admin"),

    /** An unrecognised role; treated as a plain user, never as admin. */
    Unknown("");

    companion object {
        /** Maps a backend role string to a [UserRole], defaulting to [Unknown]. */
        fun fromWire(value: String?): UserRole =
            entries.firstOrNull { it.wire == value } ?: Unknown
    }
}

/** The account's administrative capability, derived from its role. */
val UserRole.isAdmin: Boolean
    get() = this == UserRole.Admin
