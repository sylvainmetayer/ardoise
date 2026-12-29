package dev.sylvain.ardoise

import androidx.compose.foundation.isSystemInDarkTheme
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Shapes
import androidx.compose.material3.TopAppBar
import androidx.compose.material3.TopAppBarDefaults
import androidx.compose.material3.Typography
import androidx.compose.material3.darkColorScheme
import androidx.compose.material3.lightColorScheme
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.ExperimentalTextApi
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.Font
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontVariation
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.Density
import androidx.compose.ui.unit.dp
import androidx.compose.ui.text.style.TextOverflow

// Le look du site (static/tokens.css) : papier gris-bleu, encre, craie jaune, et l'ardoise, sombre dans les
// deux modes parce qu'elle est l'objet et non un fond. Les couleurs sont celles du site, converties d'OKLCH.

private val Paper = Color(0xFFF0F4F7)
private val Paper2 = Color(0xFFE5EAEE)
private val Paper3 = Color(0xFFD8DFE4)
private val Ink = Color(0xFF14212A)
private val Ink2 = Color(0xFF313F49)
private val Muted = Color(0xFF4E5A62)
private val Rule = Color(0xFFB7BFC5)
private val Edge = Color(0xFF76828B)
private val Accent = Color(0xFFEED059)
private val AccentInk = Color(0xFF0D1C27)

private val NightPaper = Color(0xFF162129)
private val NightPaper2 = Color(0xFF1E2B34)
private val NightPaper3 = Color(0xFF27353F)
private val NightInk = Color(0xFFE7ECF0)
private val NightInk2 = Color(0xFFC7CFD5)
private val NightMuted = Color(0xFFA9B3BA)
private val NightRule = Color(0xFF3D4A53)
private val NightEdge = Color(0xFF707C85)
private val NightAccent = Color(0xFFEAD070)

/** L'ardoise : la barre du haut et le tableau des soldes. */
object Board {
    val Ink = Color(0xFFEAEFF3)
    val Muted = Color(0xFFAFB9C0)
    val Chalk = Color(0xFFEED059) // la craie jaune
    val Gets = Color(0xFF7FE4A5)
    val Owes = Color(0xFFFDA297)

    val background: Color @Composable get() = if (isSystemInDarkTheme()) Color(0xFF09131A) else Color(0xFF1B2832)
    val rule: Color @Composable get() = if (isSystemInDarkTheme()) Color(0xFF2A343C) else Color(0xFF3E4952)
}

// En clair, la couleur principale est l'encre : la craie jaune ne se lit pas en texte sur le papier.
// Elle garde le bouton flottant, et devient la couleur principale la nuit et sur l'ardoise.
private val Day = lightColorScheme(
    primary = Ink, onPrimary = Paper, primaryContainer = Accent, onPrimaryContainer = AccentInk,
    secondary = Ink2, onSecondary = Paper, secondaryContainer = Accent, onSecondaryContainer = AccentInk, // un choix coché : à la craie
    tertiary = Ink2, onTertiary = Paper, tertiaryContainer = Paper3, onTertiaryContainer = Ink,
    background = Paper, onBackground = Ink, surface = Paper, onSurface = Ink,
    surfaceVariant = Paper2, onSurfaceVariant = Muted, outline = Edge, outlineVariant = Rule,
    surfaceContainerLowest = Paper, surfaceContainerLow = Paper, surfaceContainer = Paper2,
    surfaceContainerHigh = Paper2, surfaceContainerHighest = Paper3,
    error = Color(0xFFBE2323), onError = Color(0xFFFFFFFF),
)

private val Night = darkColorScheme(
    primary = NightAccent, onPrimary = AccentInk, primaryContainer = NightAccent, onPrimaryContainer = AccentInk,
    secondary = NightInk2, onSecondary = NightPaper, secondaryContainer = NightAccent, onSecondaryContainer = AccentInk,
    tertiary = NightInk2, onTertiary = NightPaper, tertiaryContainer = NightPaper3, onTertiaryContainer = NightInk,
    background = NightPaper, onBackground = NightInk, surface = NightPaper, onSurface = NightInk,
    surfaceVariant = NightPaper2, onSurfaceVariant = NightMuted, outline = NightEdge, outlineVariant = NightRule,
    surfaceContainerLowest = NightPaper, surfaceContainerLow = NightPaper, surfaceContainer = NightPaper2,
    surfaceContainerHigh = NightPaper2, surfaceContainerHighest = NightPaper3,
    error = Board.Owes, onError = AccentInk,
)

// Les deux polices du site, à graisse variable.
@OptIn(ExperimentalTextApi::class)
private fun family(res: Int) = FontFamily(
    listOf(FontWeight.Normal, FontWeight.Medium, FontWeight.SemiBold, FontWeight.Bold).map {
        Font(res, weight = it, variationSettings = FontVariation.Settings(FontVariation.weight(it.weight)))
    },
)

private val Rethink = family(R.font.rethink_sans)

/** L'écriture à la craie : le titre de la barre et ce qui s'écrit sur l'ardoise. */
val Chalk = family(R.font.shantell_sans)

private fun TextStyle.rethink() = copy(fontFamily = Rethink)

private val Type = Typography().run {
    Typography(
        displayLarge.rethink(), displayMedium.rethink(), displaySmall.rethink(),
        headlineLarge.rethink(), headlineMedium.rethink(), headlineSmall.rethink(),
        titleLarge.rethink(), titleMedium.rethink().copy(fontWeight = FontWeight.SemiBold), titleSmall.rethink(),
        bodyLarge.rethink(), bodyMedium.rethink(), bodySmall.rethink(),
        labelLarge.rethink().copy(fontWeight = FontWeight.SemiBold), labelMedium.rethink(), labelSmall.rethink(),
    )
}

private val Forms = Shapes(
    extraSmall = RoundedCornerShape(8.dp), small = RoundedCornerShape(8.dp), medium = RoundedCornerShape(10.dp),
    large = RoundedCornerShape(10.dp), extraLarge = RoundedCornerShape(16.dp),
)

@Composable
fun ArdoiseTheme(content: @Composable () -> Unit) =
    MaterialTheme(colorScheme = if (isSystemInDarkTheme()) Night else Day, typography = Type, shapes = Forms, content = content)

/** Ce qui est posé sur l'ardoise s'écrit clair, et ses boutons à la craie jaune, quel que soit le mode. */
@Composable
fun OnBoard(content: @Composable () -> Unit) = MaterialTheme(
    colorScheme = MaterialTheme.colorScheme.copy(
        primary = Board.Chalk, onPrimary = AccentInk, surface = Board.background, onSurface = Board.Ink,
        surfaceContainer = Board.background, // le fond d'un menu ouvert depuis la barre : son texte est clair lui aussi
        onSurfaceVariant = Board.Muted, outlineVariant = Board.rule,
    ),
    content = content,
)

/**
 * La barre du haut : un bandeau d'ardoise, le titre à la craie. Sa hauteur est fixe : au-delà de 130 %, un très grand
 * texte n'y laissait plus de place au titre à côté des boutons. Le reste de l'écran suit le réglage du téléphone.
 */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun BoardBar(title: String, navigation: @Composable () -> Unit = {}, actions: @Composable () -> Unit = {}) = OnBoard {
    val density = LocalDensity.current
    CompositionLocalProvider(LocalDensity provides Density(density.density, minOf(density.fontScale, 1.3f))) {
        TopAppBar(
            title = { androidx.compose.material3.Text(title, Modifier.semantics { heading() }, fontFamily = Chalk, fontWeight = FontWeight.SemiBold, maxLines = 1, overflow = TextOverflow.Ellipsis) },
            navigationIcon = navigation,
            actions = { actions() },
            colors = TopAppBarDefaults.topAppBarColors(containerColor = Board.background, titleContentColor = Board.Ink),
        )
    }
}
