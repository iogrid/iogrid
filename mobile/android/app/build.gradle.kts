import org.gradle.process.ExecOperations
import javax.inject.Inject

plugins {
    id("com.android.application")
    id("org.jetbrains.kotlin.plugin.compose")
}

val builtFor = providers.gradleProperty("processors").map { it.split(',') }.orElse(listOf("arm64-v8a", "x86_64"))

android {
    namespace = "io.iogrid.vpn"
    compileSdk = 37
    buildToolsVersion = "37.0.0"
    ndkVersion = "27.1.12297006"

    defaultConfig {
        applicationId = "io.iogrid.vpn"
        minSdk = 29
        targetSdk = 37
        versionCode = 1
        versionName = "1.0"
        // A library brings files for others too. A phone with such a processor would take the app, and it ends there without our engine.
        ndk { abiFilters.addAll(builtFor.get()) }
    }

    // Where the app comes from. "store": a store brings newer versions. "page": our own page, and the app looks there for a newer one
    // (src/page), which needs a right that a store does not give.
    flavorDimensions += "from"
    productFlavors {
        create("store") { dimension = "from" }
        create("page") { dimension = "from" }
    }

    buildTypes {
        release {
            isMinifyEnabled = true
            isShrinkResources = true
            proguardFiles(getDefaultProguardFile("proguard-android-optimize.txt"), "keep.pro")
            // The key of what people get is not here (RELEASE.md), and a package with another one must not go out by mistake.
            // So it has none, unless it is for a trial: -Ptrial.
            if (providers.gradleProperty("trial").isPresent) signingConfig = signingConfigs.getByName("debug")
        }
    }

    buildFeatures {
        compose = true
        buildConfig = true
    }
    androidResources { generateLocaleConfig = true }
    packaging { resources.excludes += setOf("/META-INF/{AL2.0,LGPL2.1}", "DebugProbesKt.bin", "kotlin/**", "**/*.kotlin_builtins") }
    dependenciesInfo { includeInApk = false }
    testOptions { unitTests.isIncludeAndroidResources = true }
    lint {
        warningsAsErrors = true
        // Newer versions appear by themselves, and must not stop a build that was good yesterday.
        disable += setOf("GradleDependency", "NewerVersionAvailable", "AndroidGradlePluginVersion")
    }
}

kotlin { compilerOptions { allWarningsAsErrors = true } }

dependencies {
    implementation(platform("androidx.compose:compose-bom:2026.09.00")) // the newest for platform 37.0
    implementation("androidx.compose.foundation:foundation")
    implementation("androidx.compose.material3:material3")
    implementation("androidx.activity:activity-compose:1.13.1")
    implementation("androidx.core:core-ktx:1.20.0")
    implementation("androidx.lifecycle:lifecycle-runtime-compose:2.11.1")
    implementation("org.jetbrains.kotlinx:kotlinx-coroutines-android:1.11.0")
    testImplementation("junit:junit:4.13.2")
    testImplementation("org.json:json:20261213")
    testImplementation("org.jetbrains.kotlinx:kotlinx-coroutines-test:1.11.0")
    // Draws the pages without a phone, for ReadableTest.
    testImplementation("org.robolectric:robolectric:4.18.1")
    testImplementation("androidx.compose.ui:ui-test-junit4")
    debugImplementation("androidx.compose.ui:ui-test-manifest")
}

/** WireGuard out of the Go code that the iPhone app has too. */
abstract class Engine @Inject constructor(private val run: ExecOperations) : DefaultTask() {
    @get:InputFiles @get:PathSensitive(PathSensitivity.RELATIVE) abstract val sources: ConfigurableFileCollection
    @get:Input abstract val processors: ListProperty<String>
    @get:Internal abstract val script: RegularFileProperty
    @get:Internal abstract val kit: DirectoryProperty
    @get:Internal abstract val work: DirectoryProperty
    @get:OutputDirectory abstract val libraries: DirectoryProperty

    @TaskAction
    fun build() {
        run.exec {
            commandLine(listOf("bash", script.get().asFile.path, libraries.get().asFile.path, work.get().asFile.path, kit.get().asFile.path) + processors.get())
        }
    }
}

/** The shape of the land and the cities of the time zones are those of the iPhone app. */
abstract class World @Inject constructor(private val files: FileSystemOperations) : DefaultTask() {
    @get:InputFiles @get:PathSensitive(PathSensitivity.NAME_ONLY) abstract val sources: ConfigurableFileCollection
    @get:OutputDirectory abstract val assets: DirectoryProperty

    @TaskAction
    fun take() {
        files.sync {
            from(sources)
            into(assets)
        }
    }
}

val engine = tasks.register<Engine>("engine") {
    val shared = rootDir.resolve("../ios/vendor/wireguard-apple-swift6/Sources/WireGuardKitGo")
    sources.from(fileTree(rootDir.resolve("engine")), fileTree(shared) { include("**/*.go", "go.mod", "go.sum") })
    processors = builtFor
    script = rootDir.resolve("engine/build.sh")
    kit = androidComponents.sdkComponents.ndkDirectory
    work = layout.buildDirectory.dir("engine")
}

/** What lies on our page beside the package, for newer/Newer.kt. */
val list = tasks.register("list") {
    val text = """{"code":${android.defaultConfig.versionCode},"sdk":${android.defaultConfig.minSdk}}""" + "\n"
    val file = layout.buildDirectory.file("outputs/iogrid-vpn-android.json")
    inputs.property("text", text)
    outputs.file(file)
    doLast { file.get().asFile.writeText(text) }
}
tasks.matching { it.name == "assemblePageRelease" }.configureEach { dependsOn(list) }

val world = tasks.register<World>("world") {
    sources.from(rootDir.resolve("../iphone/Common/land.bin"), rootDir.resolve("../iphone/Common/zones.txt"))
}

androidComponents {
    onVariants { variant ->
        variant.sources.jniLibs?.addGeneratedSourceDirectory(engine, Engine::libraries)
        variant.sources.assets?.addGeneratedSourceDirectory(world, World::assets)
    }
}
