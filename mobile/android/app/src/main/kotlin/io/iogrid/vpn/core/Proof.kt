package io.iogrid.vpn.core

/** Does the internet of this phone come out where the person asked for? A website says it, never the app itself and never our server. */
enum class Proof {
    /** Nobody has answered yet. */
    OPEN,
    GOOD,
    FAILED;

    companion object {
        fun of(report: Report, seen: Seen?): Proof = when {
            report.phase != Phase.ON || seen == null -> OPEN
            // The website sees the phone itself, or the answer came back beside the tunnel.
            seen.address == report.origin || !seen.isCarried -> FAILED
            seen.country == report.goalPlace.country -> GOOD
            else -> FAILED
        }
    }
}

/** How it stands with the VPN. The page, the notification and the tile all say this one word, so none of them says more than is true. */
enum class Standing {
    OFF,
    /** Somebody has just switched it on. */
    BEGINNING,
    /** Nobody is at the other end, and nothing leaves the phone. */
    CLOSED,
    /** Nobody is at the other end, and Android has no tunnel of ours either. */
    OPEN,
    /** The same, and no other try changes it. So nobody is looked for until the person does something. */
    HELD,
    /** The phone itself has no internet. */
    OFFLINE,
    /** To another place, as somebody has asked. Nothing leaves the phone beside the tunnel. */
    MOVING,
    /** Something else is blocked from now on, and for that the phone is open for a moment. */
    CHANGING,
    /** Somebody is at the other end, and no website has said yet whom it sees. */
    CHECKING,
    /** A website sees the country that was asked for. */
    PROTECTED,
    /** Somebody is at the other end, and nothing comes back. */
    SILENT,
    FAILED;

    val isBad: Boolean get() = this == OPEN || this == SILENT || this == FAILED

    companion object {
        fun of(report: Report, seen: Seen?): Standing = when {
            report.phase == Phase.OFF -> OFF
            report.phase == Phase.CONNECTING && report.isAsked -> BEGINNING
            report.phase != Phase.ON && !report.holds -> OPEN
            report.problem == Problem.OFFLINE -> OFFLINE
            report.phase == Phase.ON -> if (report.problem == Problem.SILENT) SILENT else when (Proof.of(report, seen)) {
                Proof.OPEN -> CHECKING
                Proof.GOOD -> PROTECTED
                Proof.FAILED -> FAILED
            }
            report.opens -> CHANGING
            report.isAsked -> MOVING
            else -> if (report.problem?.isFinal == true) HELD else CLOSED
        }
    }
}
