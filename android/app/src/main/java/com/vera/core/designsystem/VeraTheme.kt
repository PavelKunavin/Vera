package com.vera.core.designsystem

import androidx.compose.foundation.isSystemInDarkTheme
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.darkColorScheme
import androidx.compose.material3.lightColorScheme
import androidx.compose.runtime.Composable
import androidx.compose.ui.graphics.Color

/**
 * A minimal Material 3 theme. The palette is intentionally small for this
 * stage: a calm indigo primary is enough to give Vera a recognisable, uncluttered
 * identity without a bespoke design system yet.
 */
private val VeraLightColors = lightColorScheme(
    primary = Color(0xFF4C5BD4),
    onPrimary = Color.White,
    primaryContainer = Color(0xFFDEE0FF),
    onPrimaryContainer = Color(0xFF00105C),
    surface = Color(0xFFFDFBFF),
    background = Color(0xFFFDFBFF),
    error = Color(0xFFBA1A1A),
)

private val VeraDarkColors = darkColorScheme(
    primary = Color(0xFFBBC3FF),
    onPrimary = Color(0xFF1A2678),
    primaryContainer = Color(0xFF333E8F),
    onPrimaryContainer = Color(0xFFDEE0FF),
    surface = Color(0xFF1B1B1F),
    background = Color(0xFF1B1B1F),
    error = Color(0xFFFFB4AB),
)

@Composable
fun VeraTheme(
    darkTheme: Boolean = isSystemInDarkTheme(),
    content: @Composable () -> Unit,
) {
    MaterialTheme(
        colorScheme = if (darkTheme) VeraDarkColors else VeraLightColors,
        content = content,
    )
}
