package com.vera.feature.catalog.data

import com.vera.feature.auth.domain.AuthTokenStorage

/** A small in-memory [AuthTokenStorage] for catalog repository tests. */
class FakeTokenStorageForCatalog(private var token: String? = "test-token") : AuthTokenStorage {
    override fun load(): String? = token
    override fun save(token: String) {
        this.token = token
    }

    override fun clear() {
        token = null
    }
}
