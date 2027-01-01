package io.iogrid.vpn.tunnel

import io.iogrid.vpn.core.Phase
import io.iogrid.vpn.core.Problem
import io.iogrid.vpn.core.Report
import io.iogrid.vpn.core.Seen
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

class VpnTest {
    private val on = Report(Phase.ON, "jp-tokyo", arrivals = 3)

    /** In a real run the tile went on saying "on", and a tap on it did nothing. */
    @Test fun nothingSaysOnAfterTheEnd() {
        for (last in listOf(on, Report(Phase.MOVING, "jp-tokyo", arrivals = 3), Report(place = "jp-tokyo", arrivals = 3))) {
            Vpn.told.value = on
            Vpn.toldSeen.value = Seen("203.0.113.9", "JP", 212)
            Vpn.over(last)
            assertEquals(Report(place = "jp-tokyo", arrivals = 3), Vpn.report.value)
            assertNull(Vpn.seen.value)
        }
    }

    @Test fun theReasonStays() {
        Vpn.told.value = on
        Vpn.over(Report(place = "jp-tokyo", problem = Problem.TAKEN))
        assertEquals(Problem.TAKEN, Vpn.report.value.problem)
    }
}
