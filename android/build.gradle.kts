// Root build file. Plugins are declared here (without applying them) so that
// every module resolves the same, pinned versions.
//
// Versions are a known-working combination for the Termux/ARM64 environment
// (see AI/design/VERA_ARCHITECTURE_DECISION.md). Do not bump them without a
// concrete, verified reason.
plugins {
    id("com.android.application") version "8.8.2" apply false
    id("org.jetbrains.kotlin.android") version "2.2.0" apply false
    id("org.jetbrains.kotlin.plugin.compose") version "2.2.0" apply false
}
