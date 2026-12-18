package com.kodbrew.openoutbox

import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.delay
import kotlinx.coroutines.future.await
import kotlinx.coroutines.runInterruptible
import kotlinx.coroutines.withTimeoutOrNull
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import java.io.ByteArrayOutputStream
import java.io.IOException
import java.io.InputStream
import java.net.URI
import java.net.http.HttpClient
import java.net.http.HttpRequest
import java.net.http.HttpResponse
import java.time.Duration
import java.util.UUID
import java.util.concurrent.ThreadLocalRandom

internal val json: Json = Json {
    ignoreUnknownKeys = true
    explicitNulls = false
    coerceInputValues = true
    encodeDefaults = false
}

internal const val DEFAULT_TIMEOUT_MILLIS: Long = 10_000
internal const val DEFAULT_RETRIES: Int = 3
internal const val DEFAULT_RETRY_BASE_MILLIS: Long = 200

private const val MAX_BODY_BYTES = 16 shl 20
private const val USER_AGENT = "openoutbox-kotlin/${OpenOutbox.VERSION}"
private val RETRYABLE = setOf("unavailable", "deadline_exceeded", "unknown", "aborted")

/**
 * Calls `openoutbox.v1.MailService` with the Connect protocol's JSON form, the same way as the TypeScript SDK: one
 * POST per attempt, each attempt bounded by [timeoutMillis], retries with backoff ([retryBaseMillis], then ×4, with
 * ±20 % jitter) for network errors, timeouts and the codes unavailable, deadline_exceeded, unknown and aborted. The
 * request body is built once, so a retry sends the same idempotency key. Nothing is logged.
 */
internal class Transport(
    baseUrl: String,
    private val apiKey: String,
    private val timeoutMillis: Long,
    private val retries: Int,
    private val retryBaseMillis: Long,
    allowInsecureHttp: Boolean,
) {
    private val base = baseUrl.trimEnd('/')
    private val client: HttpClient

    init {
        require(timeoutMillis > 0) { "openoutbox: timeoutMillis must be positive" }
        require(retries >= 0) { "openoutbox: retries must not be negative" }
        require(retryBaseMillis >= 0) { "openoutbox: retryBaseMillis must not be negative" }
        val https = checkBaseUrl(base, allowInsecureHttp)
        client = HttpClient.newBuilder()
            // A redirect would carry the Authorization header to another URL; a 3xx is an error instead.
            .followRedirects(HttpClient.Redirect.NEVER)
            .connectTimeout(Duration.ofMillis(timeoutMillis))
            // Plain http stays on HTTP/1.1: no h2c upgrade attempt.
            .version(if (https) HttpClient.Version.HTTP_2 else HttpClient.Version.HTTP_1_1)
            .build()
    }

    suspend fun call(method: String, body: JsonObject): String {
        val request = HttpRequest.newBuilder(URI.create("$base/openoutbox.v1.MailService/$method"))
            .header("Content-Type", "application/json")
            .header("Connect-Protocol-Version", "1")
            .header("Authorization", "Bearer $apiKey")
            .header("User-Agent", USER_AGENT)
            .POST(HttpRequest.BodyPublishers.ofString(body.toString(), Charsets.UTF_8))
            .build()
        var wait = retryBaseMillis
        var attempt = 0
        while (true) {
            val failure = when (val r = attempt(request)) {
                is Outcome.Ok -> return r.body
                is Outcome.Failed -> r
            }
            val retryable = failure.code in RETRYABLE
            if (!retryable || attempt >= retries) {
                throw OpenOutboxException(failure.code, failure.reason, retryable, failure.cause)
            }
            delay(jitter(wait))
            wait *= 4
            attempt++
        }
    }

    private sealed class Outcome {
        class Ok(val body: String) : Outcome()
        class Failed(val code: String, val reason: String, val cause: Throwable? = null) : Outcome()
    }

    /** One attempt, bounded by [timeoutMillis] as a whole (the one timeout), including reading the body. */
    private suspend fun attempt(request: HttpRequest): Outcome {
        val res = try {
            withTimeoutOrNull(timeoutMillis) {
                val response = client.sendAsync(request, HttpResponse.BodyHandlers.ofInputStream()).await()
                val text = runInterruptible(Dispatchers.IO) { response.body().use { readLimited(it) } }
                response.statusCode() to text
            }
        } catch (e: ResponseTooLarge) {
            // The server did answer; asking again would get the same answer.
            return Outcome.Failed("internal", "response_too_large", e)
        } catch (e: IOException) {
            return Outcome.Failed("unavailable", "unreachable", e)
        } catch (e: InterruptedException) {
            // An interrupt asks the thread to stop: do not retry. Blocking restores the flag on the caller's thread.
            throw interrupted(e)
        } ?: return Outcome.Failed("deadline_exceeded", "timeout")
        val (status, text) = res
        if (status in 200..299) return Outcome.Ok(text)
        // Redirects are never followed (see the client builder), and a 3xx is not retried.
        if (status in 300..399) return Outcome.Failed("http_$status", "http_$status")
        val err = try {
            json.parseToJsonElement(text) as? JsonObject
        } catch (e: Exception) {
            null
        }
        val code = (err?.get("code") as? JsonPrimitive)?.takeIf { it.isString }?.content
            ?: return Outcome.Failed(codeForHttpStatus(status), "http_$status")
        val reason = (err["message"] as? JsonPrimitive)?.takeIf { it.isString }?.content ?: ""
        return Outcome.Failed(code, reason)
    }
}

/** How connect-go maps an HTTP status without a Connect error body to a code; the same table in every SDK. */
internal fun codeForHttpStatus(status: Int): String = when (status) {
    400 -> "internal"
    401 -> "unauthenticated"
    403 -> "permission_denied"
    404 -> "unimplemented"
    429, 502, 503, 504 -> "unavailable"
    else -> "unknown"
}

private class ResponseTooLarge : IOException("openoutbox: response larger than $MAX_BODY_BYTES bytes")

private val USERINFO = Regex("^((?:[^:/?#]+:)?//)?[^/?#]*@")

/** The URL without its user:password@ part, which an error message must not echo. */
internal fun withoutUserinfo(url: String): String = USERINFO.replace(url, "$1")

private val LOOPBACK_HOSTS = setOf("localhost", "127.0.0.1", "::1", "[::1]")

/**
 * Accepts https, and plain http only for a loopback host or when the caller opts in, so the token never crosses the
 * network in cleartext by mistake. Returns true for https.
 */
internal fun checkBaseUrl(baseUrl: String, allowInsecureHttp: Boolean): Boolean {
    val shown = withoutUserinfo(baseUrl)
    val uri = try {
        URI(baseUrl)
    } catch (e: Exception) {
        throw IllegalArgumentException("openoutbox: baseUrl must be an http(s) URL with a host, got \"$shown\"")
    }
    val scheme = uri.scheme?.lowercase()
    val host = uri.host?.lowercase()
    require((scheme == "https" || scheme == "http") && !host.isNullOrEmpty()) {
        "openoutbox: baseUrl must be an http(s) URL with a host, got \"$shown\""
    }
    require(scheme == "https" || allowInsecureHttp || host in LOOPBACK_HOSTS) {
        "openoutbox: baseUrl must use https, got \"$shown\". Plain http is allowed only for localhost, 127.0.0.1 " +
            "and ::1, or when you opt in with allowInsecureHttp = true (for a private network only)."
    }
    return scheme == "https"
}

private val API_KEY = Regex("^(oobs|kbms)_(live|test)_")

/** oobs_live_…, oobs_test_…, or the kbms_ secrets of earlier releases. */
internal fun checkApiKey(apiKey: String) {
    require(API_KEY.containsMatchIn(apiKey)) {
        "openoutbox: api_key_format: the API key must start with oobs_live_ or oobs_test_"
    }
}

private val IDEMPOTENCY_KEY = Regex("^[\\x21-\\x7e]{1,128}$")

internal fun validIdempotencyKey(key: String): Boolean = IDEMPOTENCY_KEY.matches(key)

internal fun newKey(): String = "sdk-${UUID.randomUUID()}"

/** ±20 % around the nominal backoff, so clients that failed together do not retry in step. */
internal fun jitter(millis: Long): Long = (millis * (0.8 + 0.4 * ThreadLocalRandom.current().nextDouble())).toLong()

/** The exception for an interrupted call: code `canceled`, never retried. The caller restores the interrupt flag. */
internal fun interrupted(e: InterruptedException): OpenOutboxException =
    OpenOutboxException("canceled", "interrupted", false, e)

private fun readLimited(input: InputStream): String {
    val out = ByteArrayOutputStream()
    val buf = ByteArray(8192)
    while (true) {
        val n = input.read(buf)
        if (n < 0) break
        if (out.size() + n > MAX_BODY_BYTES) throw ResponseTooLarge()
        out.write(buf, 0, n)
    }
    return out.toString("UTF-8")
}
