import java.util.Properties

plugins {
    id("com.android.application")
    id("dev.flutter.flutter-gradle-plugin")
}

// Default Media Receiver app id. Override with CAST_RECEIVER_APP_ID in the
// environment or as a Gradle property (-PCAST_RECEIVER_APP_ID=...) at build
// time; no Dart changes required.
val castReceiverAppId = (project.findProperty("CAST_RECEIVER_APP_ID") as String?)
    ?: System.getenv("CAST_RECEIVER_APP_ID")
    ?: "CC1AD845"

// Release signing material comes from mobile/android/key.properties locally or
// from repository secrets in CI. Both the file and the keystore are gitignored.
val keystorePropertiesFile = rootProject.file("key.properties")
val keystoreProperties = Properties().apply {
    if (keystorePropertiesFile.exists()) {
        keystorePropertiesFile.inputStream().use { load(it) }
    }
}

android {
    namespace = "xyz.vandijke.sodapop"
    // play-services-cast-framework 23 depends on mediarouter 1.9.0-beta01,
    // which requires compiling against Android 37 or newer.
    compileSdk = 37
    ndkVersion = flutter.ndkVersion

    buildFeatures {
        resValues = true
    }

    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }

    defaultConfig {
        applicationId = "xyz.vandijke.sodapop"
        minSdk = flutter.minSdkVersion
        targetSdk = flutter.targetSdkVersion
        versionCode = flutter.versionCode
        versionName = flutter.versionName
        resValue("string", "cast_receiver_app_id", castReceiverAppId)
    }

    signingConfigs {
        if (keystorePropertiesFile.exists()) {
            create("release") {
                storeFile = rootProject.file(keystoreProperties.getProperty("storeFile"))
                storePassword = keystoreProperties.getProperty("storePassword")
                keyAlias = keystoreProperties.getProperty("keyAlias")
                keyPassword = keystoreProperties.getProperty("keyPassword")
            }
        }
    }

    val releaseSigningConfig = if (keystorePropertiesFile.exists()) {
        signingConfigs.getByName("release")
    } else {
        signingConfigs.getByName("debug")
    }

    buildTypes {
        release {
            // Falls back to the debug key for local builds without a keystore.
            signingConfig = releaseSigningConfig
        }
    }
}

kotlin {
    compilerOptions {
        jvmTarget = org.jetbrains.kotlin.gradle.dsl.JvmTarget.JVM_17
    }
}

dependencies {
    implementation("com.google.android.gms:play-services-cast-framework:23.0.0")
}

flutter {
    source = "../.."
}
