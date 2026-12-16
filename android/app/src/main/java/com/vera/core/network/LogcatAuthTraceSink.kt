package com.vera.core.network

import android.util.Log
import com.vera.BuildConfig

/**
 * AUTH-TRACE: temporary debug sink that writes [AuthTrace] lines to Logcat.
 * A no-op in release builds. Remove together with [AuthTrace].
 */
class LogcatAuthTraceSink : AuthTraceSink {

    override fun log(line: String) {
        if (BuildConfig.DEBUG) {
            Log.i(TAG, line)
        }
    }

    private companion object {
        const val TAG = "VeraAuthTrace"
    }
}
