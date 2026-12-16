package com.vera.feature.cinemaroom.domain

/**
 * A change to a room's film selection, as delivered by the realtime channel or
 * read back from the room. [version] is the room's monotonic selection version,
 * so a consumer can ignore a stale update (an out-of-order realtime event, or an
 * event that arrived after a newer REST response).
 */
data class RoomSelectionUpdate(
    val contentId: String?,
    val version: Long,
    val selectedAt: String? = null,
)
