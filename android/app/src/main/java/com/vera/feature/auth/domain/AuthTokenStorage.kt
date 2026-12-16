package com.vera.feature.auth.domain

/**
 * Persists the session token between app launches.
 *
 * The token is a secret: implementations must store it encrypted (Android
 * Keystore) and must never write it to logs, UI state or unencrypted storage.
 */
interface AuthTokenStorage {

    /** Returns the stored token, or null when none is present. */
    fun load(): String?

    /** Stores [token], replacing any previous value. */
    fun save(token: String)

    /** Removes any stored token. Safe to call when nothing is stored. */
    fun clear()
}
