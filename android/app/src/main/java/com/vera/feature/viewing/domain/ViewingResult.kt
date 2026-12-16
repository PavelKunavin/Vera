package com.vera.feature.viewing.domain

/** Outcome of a viewing or billing operation. */
sealed interface ViewingResult<out T> {

    /** The operation succeeded and [value] is the result. */
    data class Success<T>(val value: T) : ViewingResult<T>

    /** The operation failed; [error] describes why. */
    data class Failure(val error: ViewingError) : ViewingResult<Nothing>
}
