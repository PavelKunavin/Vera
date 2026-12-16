plugins {
    id("com.android.application")
    id("org.jetbrains.kotlin.android")
    id("org.jetbrains.kotlin.plugin.compose")
}

android {
    namespace = "com.vera"
    compileSdk = 35

    defaultConfig {
        applicationId = "com.vera"
        minSdk = 23
        targetSdk = 35
        versionCode = 1
        versionName = "0.1.0"

        testInstrumentationRunner = "androidx.test.runner.AndroidJUnitRunner"
    }

    buildTypes {
        debug {
            // The backend runs on the same physical device during development and
            // listens on the loopback interface. Cleartext HTTP is allowed for it
            // only through the debug network-security-config.
            buildConfigField("String", "BASE_URL", "\"http://127.0.0.1:8081\"")
        }
        release {
            // Placeholder for the remote production backend. HTTPS only; no
            // cleartext allowance is configured for release builds.
            buildConfigField("String", "BASE_URL", "\"https://api.vera.example\"")
            isMinifyEnabled = false
            proguardFiles(
                getDefaultProguardFile("proguard-android-optimize.txt"),
                "proguard-rules.pro",
            )
        }
    }

    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }

    buildFeatures {
        compose = true
        buildConfig = true
    }

    packaging {
        resources {
            excludes += "/META-INF/{AL2.0,LGPL2.1}"
        }
    }
}

kotlin {
    compilerOptions {
        jvmTarget.set(org.jetbrains.kotlin.gradle.dsl.JvmTarget.JVM_17)
    }
}

dependencies {
    implementation(platform("androidx.compose:compose-bom:2025.06.01"))
    implementation("androidx.compose.ui:ui")
    implementation("androidx.compose.ui:ui-graphics")
    implementation("androidx.compose.ui:ui-tooling-preview")
    implementation("androidx.compose.material3:material3")

    implementation("androidx.core:core-ktx:1.13.1")
    implementation("androidx.activity:activity-compose:1.10.1")
    implementation("androidx.lifecycle:lifecycle-runtime-compose:2.8.7")
    implementation("androidx.lifecycle:lifecycle-viewmodel-compose:2.8.7")

    implementation("org.jetbrains.kotlinx:kotlinx-coroutines-android:1.8.0")

    // HTTP client and JSON. OkHttp is a stable, JVM-only client that builds and
    // runs on Android ARM64 without native code; Gson is used for the small,
    // strictly-typed request/response DTOs.
    implementation("com.squareup.okhttp3:okhttp:4.12.0")
    implementation("com.google.code.gson:gson:2.11.0")

    // Media3/ExoPlayer for real video playback. ExoPlayer is the standard Android
    // media engine and Media3 is its current generation. The player is driven by
    // the server-authoritative playback state (see feature/viewing/playback) and
    // never decides play/pause or the position on its own; it only renders and
    // applies the synchronizer's decisions. The UI artifact supplies the
    // PlayerView used from Compose.
    implementation("androidx.media3:media3-exoplayer:1.4.1")
    implementation("androidx.media3:media3-ui:1.4.1")

    debugImplementation("androidx.compose.ui:ui-tooling")

    testImplementation("junit:junit:4.13.2")
    testImplementation("org.jetbrains.kotlinx:kotlinx-coroutines-test:1.8.0")
}
