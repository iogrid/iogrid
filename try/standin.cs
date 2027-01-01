// A service that does nothing, in the place of iogridd: the package without the program.
using System.ServiceProcess;

class StandIn : ServiceBase {
    static int Main(string[] words) {
        if (words.Length > 0 && words[0] == "status") return 4;
        if (words.Length > 0 && words[0] == "run") Run(new StandIn { ServiceName = "iogridd" });
        return 0;
    }
}
