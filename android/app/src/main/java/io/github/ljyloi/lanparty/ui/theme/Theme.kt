package io.github.ljyloi.lanparty.ui.theme

import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.darkColorScheme
import androidx.compose.runtime.Composable
import androidx.compose.ui.graphics.Color

val BgCanvas = Color(0xFF090D16)
val BgSurface = Color(0xFF111827)
val BgSurfaceElevated = Color(0xFF1A2334)
val BorderSubtle = Color(0xFF25324A)

val AccentCyan = Color(0xFF38BDF8)
val AccentEmerald = Color(0xFF34D399)
val AccentAmber = Color(0xFFFBBF24)
val AccentRose = Color(0xFFFB7185)

val TextPrimary = Color(0xFFF1F5F9)
val TextSecondary = Color(0xFF94A3B8)
val TextMuted = Color(0xFF64748B)

private val LanPartyDarkScheme = darkColorScheme(
    primary = AccentCyan,
    onPrimary = Color(0xFF04131E),
    secondary = AccentEmerald,
    onSecondary = Color(0xFF041C14),
    tertiary = AccentAmber,
    background = BgCanvas,
    onBackground = TextPrimary,
    surface = BgSurface,
    onSurface = TextPrimary,
    surfaceVariant = BgSurfaceElevated,
    onSurfaceVariant = TextSecondary,
    outline = BorderSubtle,
    error = AccentRose,
)

@Composable
fun LanPartyTheme(content: @Composable () -> Unit) {
    MaterialTheme(
        colorScheme = LanPartyDarkScheme,
        content = content,
    )
}
