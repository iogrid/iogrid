package io.iogrid.vpn.core

/** Does the internet of this phone come out where the person wanted? A website says it, never the app itself. */
enum class Proof {
    /** Nobody has answered yet. */
    OPEN,
    GOOD,
    FAILED;

    companion object {
        fun of(report: Report, seen: Seen?): Proof = when {
            report.phase != Phase.ON || seen == null -> OPEN
            seen.country == Place(report.place).country -> GOOD
            else -> FAILED
        }
    }
}
