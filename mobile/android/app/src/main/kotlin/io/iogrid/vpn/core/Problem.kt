package io.iogrid.vpn.core

import java.io.IOException

/** What can go wrong, as a person sees it. Its words are in the resources. */
enum class Problem {
    NOBODY_THERE, SHARE_USED, NO_ANSWER, OFFLINE, SERVICE_DOWN, NOT_ALLOWED, BROKEN, SILENT, NO_ENTRY, STOPPED,

    /** Too many others from the same network have begun just now. */
    MANY_NEW,

    /** The Keystore of Android does not open the number of this phone. */
    NO_KEY,

    /** Another VPN is on now. Android has only one at a time. */
    TAKEN;

    /** Another place may help. */
    val elsewhere: Boolean get() = this == NOBODY_THERE || this == NO_ANSWER || this == SILENT

    /** No other try changes it today. */
    val isFinal: Boolean get() = this == SHARE_USED || this == STOPPED || this == NOT_ALLOWED || this == TAKEN

    companion object {
        fun of(error: Throwable): Problem = when (error) {
            is Trouble -> error.problem
            is IOException -> SERVICE_DOWN
            else -> BROKEN
        }
    }
}

class Trouble(val problem: Problem) : Exception(problem.name)
