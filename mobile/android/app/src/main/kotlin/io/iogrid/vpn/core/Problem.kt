package io.iogrid.vpn.core

import java.io.IOException

/** What can go wrong, as a person sees it. Its words are in the resources. */
enum class Problem {
    NOBODY_THERE, NO_ANSWER, OFFLINE, SERVICE_DOWN, NOT_ALLOWED, BROKEN, SILENT, NO_ENTRY, STOPPED,

    /** Less than a hundredth of a GB can be paid. */
    USED_UP,

    /** Nobody is signed in here. */
    SIGN_IN,

    /** Somebody has ended the key of this phone, on another device. */
    SIGNED_OUT,

    /** Our server takes no more questions of this kind for a time. */
    MANY_TRIES,

    /** The Keystore of Android does not open what this phone has kept. */
    NO_KEY,

    /** Another VPN is on now. Android has only one at a time. */
    TAKEN;

    /** Another place may help. */
    val elsewhere: Boolean get() = this == NOBODY_THERE || this == NO_ANSWER || this == SILENT

    /** No other try changes it: a VPN that is on goes off. */
    val isFinal: Boolean get() = this == USED_UP || this == STOPPED || isSignedOut || this == NOT_ALLOWED || this == TAKEN

    val isSignedOut: Boolean get() = this == SIGN_IN || this == SIGNED_OUT

    companion object {
        fun of(error: Throwable): Problem = when (error) {
            is Trouble -> error.problem
            is IOException -> SERVICE_DOWN
            else -> BROKEN
        }
    }
}

class Trouble(val problem: Problem) : Exception(problem.name)
