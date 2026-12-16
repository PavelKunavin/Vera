package com.vera.feature.viewing.data

import com.vera.feature.auth.domain.AuthTokenStorage

/** A small in-memory [AuthTokenStorage] for viewing repository tests. */
class FakeTokenStorageForViewing(private var token: String? = "test-token") : AuthTokenStorage {
    override fun load(): String? = token
    override fun save(token: String) {
        this.token = token
    }

    override fun clear() {
        token = null
    }
}
