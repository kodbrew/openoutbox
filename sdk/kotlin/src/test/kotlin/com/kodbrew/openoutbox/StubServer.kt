package com.kodbrew.openoutbox

import com.sun.net.httpserver.HttpServer
import java.net.InetAddress
import java.net.InetSocketAddress
import java.util.concurrent.CopyOnWriteArrayList
import java.util.concurrent.ExecutorService
import java.util.concurrent.Executors

/** A local HTTP server that records requests and answers with [handler]. */
class StubServer(private val handler: (Req) -> Reply) : AutoCloseable {
    class Req(val method: String, val path: String, val headers: Map<String, String?>, val body: String) {
        fun header(name: String): String? = headers[name.lowercase()]
    }

    class Reply @JvmOverloads constructor(
        val status: Int,
        val body: String = "",
        val delayMillis: Long = 0,
        val contentType: String = "application/json",
        val headers: Map<String, String> = emptyMap(),
    )

    val requests: MutableList<Req> = CopyOnWriteArrayList()
    private val executor: ExecutorService = Executors.newCachedThreadPool()
    private val server: HttpServer = HttpServer.create(InetSocketAddress(InetAddress.getLoopbackAddress(), 0), 0)

    val url: String get() = "http://127.0.0.1:${server.address.port}"

    init {
        server.executor = executor
        server.createContext("/") { ex ->
            try {
                val body = ex.requestBody.readBytes().toString(Charsets.UTF_8)
                val headers = ex.requestHeaders.entries.associate { (k, v) -> k.lowercase() to v.firstOrNull() }
                val path = ex.requestURI.rawPath + (ex.requestURI.rawQuery?.let { "?$it" } ?: "")
                val req = Req(ex.requestMethod, path, headers, body)
                requests.add(req)
                val reply = handler(req)
                if (reply.delayMillis > 0) Thread.sleep(reply.delayMillis)
                val bytes = reply.body.toByteArray(Charsets.UTF_8)
                ex.responseHeaders.add("Content-Type", reply.contentType)
                reply.headers.forEach { (k, v) -> ex.responseHeaders.add(k, v) }
                ex.sendResponseHeaders(reply.status, if (bytes.isEmpty()) -1 else bytes.size.toLong())
                if (bytes.isNotEmpty()) ex.responseBody.use { it.write(bytes) }
            } catch (e: Exception) {
                // The client gave up (timeout test) or the server is stopping.
            } finally {
                ex.close()
            }
        }
        server.start()
    }

    override fun close() {
        server.stop(0)
        executor.shutdownNow()
    }
}
