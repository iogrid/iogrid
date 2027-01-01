package io.iogrid.vpn.tunnel

import io.iogrid.vpn.core.Wire

/** WireGuard in Go, out of mobile/android/engine. */
object Engine : Wire {
    init { System.loadLibrary("iogrid") }

    external override fun start(descriptor: Int): Int
    external override fun prepare(number: Int, settings: String): IntArray?
    external override fun set(number: Int, settings: String): Int
    external override fun moved(number: Int)
    external override fun counters(number: Int): String?
    external override fun stop(number: Int)
    external override fun question(): String?
    external override fun secondKey(seed: String, sealed: String, theirs: String, mine: String): String?

    external fun newKey(): String?
    external fun publicKey(private: String): String?
}
