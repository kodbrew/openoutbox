import com.vanniktech.maven.publish.JavadocJar
import com.vanniktech.maven.publish.KotlinJvm
import com.vanniktech.maven.publish.SourcesJar
import org.jetbrains.kotlin.gradle.dsl.JvmTarget

plugins {
    kotlin("jvm") version "2.4.21"
    kotlin("plugin.serialization") version "2.4.21"
    id("org.jetbrains.dokka") version "2.3.0"
    id("com.vanniktech.maven.publish") version "0.37.0"
}

group = "com.kodbrew"
version = "0.3.0"

dependencies {
    implementation("org.jetbrains.kotlinx:kotlinx-serialization-json:1.13.0")
    implementation("org.jetbrains.kotlinx:kotlinx-coroutines-core:1.11.0")

    testImplementation(platform("org.junit:junit-bom:5.14.4"))
    testImplementation("org.junit.jupiter:junit-jupiter")
    testRuntimeOnly("org.junit.platform:junit-platform-launcher")
}

// Java 11 bytecode and the Java 11 API only.
java {
    sourceCompatibility = JavaVersion.VERSION_11
    targetCompatibility = JavaVersion.VERSION_11
}

kotlin {
    explicitApi()
    compilerOptions {
        jvmTarget.set(JvmTarget.JVM_11)
        freeCompilerArgs.add("-Xjdk-release=11")
    }
}

tasks.withType<JavaCompile>().configureEach {
    options.release.set(11)
}

tasks.test {
    useJUnitPlatform()
    // The SDK's VERSION constant must match this build's version (a test checks it).
    systemProperty("openoutbox.version", version.toString())
    // The live-server tests run only when OPENOUTBOX_IT_URL and OPENOUTBOX_IT_KEY are set.
    listOf("OPENOUTBOX_IT_URL", "OPENOUTBOX_IT_KEY", "OPENOUTBOX_IT_FROM").forEach { name ->
        System.getenv(name)?.let { environment(name, it) }
    }
}

// Maven Central publishing, prepared but run only by a release workflow.
// Credentials and the signing key come from ORG_GRADLE_PROJECT_* environment
// variables: mavenCentralUsername, mavenCentralPassword, signingInMemoryKey,
// signingInMemoryKeyId and signingInMemoryKeyPassword.
mavenPublishing {
    configure(
        KotlinJvm(
            javadocJar = JavadocJar.Dokka("dokkaGeneratePublicationHtml"),
            sourcesJar = SourcesJar.Sources(),
        ),
    )
    publishToMavenCentral()
    if (providers.gradleProperty("signingInMemoryKey").isPresent) {
        signAllPublications()
    }
    coordinates("com.kodbrew", "openoutbox", version.toString())
    pom {
        name.set("OpenOutbox")
        description.set("Kotlin and Java client for OpenOutbox, the self-hosted mail sending service on Amazon SES.")
        inceptionYear.set("2026")
        url.set("https://kodbrew.github.io/openoutbox/")
        licenses {
            license {
                name.set("Apache-2.0")
                url.set("https://www.apache.org/licenses/LICENSE-2.0.txt")
                distribution.set("repo")
            }
        }
        developers {
            developer {
                id.set("kodbrew")
                name.set("Kodbrew")
                url.set("https://github.com/kodbrew")
            }
        }
        scm {
            url.set("https://github.com/kodbrew/openoutbox")
            connection.set("scm:git:https://github.com/kodbrew/openoutbox.git")
            developerConnection.set("scm:git:ssh://git@github.com/kodbrew/openoutbox.git")
        }
    }
}
