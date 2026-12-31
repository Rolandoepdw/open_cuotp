package com.opencuotp.worker.service

import java.text.SimpleDateFormat
import java.util.ArrayDeque
import java.util.Date
import java.util.Locale

/** In-memory ring buffer shared between the service, receivers and UI. */
object WorkerLog {
    private const val MAX_LINES = 120
    private val lines = ArrayDeque<String>()
    private val timeFormat = SimpleDateFormat("HH:mm:ss", Locale.getDefault())

    @Volatile
    var status: String = "Sin iniciar"

    @Volatile
    var lastSend: String = ""

    @Synchronized
    fun add(message: String) {
        val line = "${timeFormat.format(Date())}  $message"
        lines.addLast(line)
        while (lines.size > MAX_LINES) lines.removeFirst()
    }

    @Synchronized
    fun snapshot(): List<String> = lines.toList()

    fun updateStatus(value: String) {
        status = value
    }

    fun updateLastSend(value: String) {
        lastSend = value
    }
}
