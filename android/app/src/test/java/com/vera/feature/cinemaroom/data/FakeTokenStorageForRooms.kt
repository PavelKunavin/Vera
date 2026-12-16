package com.vera.feature.cinemaroom.data

import com.vera.feature.auth.domain.AuthTokenStorage

/** A small in-memory [AuthTokenStorage] for repository tests. */
class FakeTokenStorageForRooms(private var token: String? = "test-token") : AuthTokenStorage {
    override fun load(): String? = token
    override fun save(token: String) {
        this.token = token
    }

    override fun clear() {
        token = null
    }
}
