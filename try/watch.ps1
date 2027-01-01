# Dot-sourced. Two threads of this process: one writes four times a second, straight to the disk, what the step does
# and which of our processes are there. The other one stops Windows itself with a memory dump when a phase lasts
# too long. What was seen is handed in after the next start of the machine (try/boot.ps1).
if (-not ('Watch.It' -as [type])) {
    Add-Type -TypeDefinition @'
using System; using System.Diagnostics; using System.IO; using System.Linq; using System.Net.Http; using System.Runtime.InteropServices; using System.Text; using System.Threading;
namespace Watch {
public static class It {
    [DllImport("ntdll.dll")] static extern int RtlAdjustPrivilege(int privilege, bool on, bool thread, out bool before);
    [DllImport("ntdll.dll")] static extern int NtSetInformationProcess(IntPtr process, int what, ref int value, int size);
    [DllImport("kernel32.dll")] static extern bool TerminateProcess(IntPtr process, uint code);
    static long net = Environment.TickCount64; static volatile string phase = "begins"; static long since = Environment.TickCount64; static int limit;
    static readonly HttpClient http = new HttpClient { Timeout = TimeSpan.FromSeconds(15) };
    static string E(string name) { return Environment.GetEnvironmentVariable(name); }
    // Says it at once, and waits for no answer.
    static void Say(string what) {
        var ask = new HttpRequestMessage(HttpMethod.Post, "https://api.github.com/repos/" + E("GITHUB_REPOSITORY") + "/statuses/" + E("GITHUB_SHA"));
        ask.Headers.Add("Authorization", "Bearer " + E("GITHUB_TOKEN")); ask.Headers.Add("User-Agent", "try");
        ask.Content = new StringContent("{\"state\":\"pending\",\"context\":\"hang/" + E("LEG") + "\",\"description\":\"" + DateTime.UtcNow.ToString("HH:mm:ss.f") + " " + what + "\"}", Encoding.UTF8, "application/json");
        http.SendAsync(ask);
    }
    public static void Phase(string what) { phase = what; Interlocked.Exchange(ref since, Environment.TickCount64); if (E("SAYS") == "true") Say(what); }
    static long For() { return Environment.TickCount64 - Interlocked.Read(ref since); }
    // Windows stops at once when a process that it takes for its own ends, and waits for no driver before.
    public static void Fall() { bool before; int one = 1; RtlAdjustPrivilege(20, true, false, out before); NtSetInformationProcess((IntPtr)(-1), 29, ref one, 4); TerminateProcess((IntPtr)(-1), 1); }
    public static void Begin(string file, int seconds) {
        limit = seconds;
        var writes = new Thread(() => {
            var to = new FileStream(file, FileMode.Append, FileAccess.Write, FileShare.ReadWrite, 1, FileOptions.WriteThrough);
            var last = "";
            while (true) {
                string now;
                try {
                    now = string.Join(" ", Process.GetProcesses().Where(p => p.ProcessName.StartsWith("iogrid") || p.ProcessName == "msiexec" || p.ProcessName == "answer" || p.ProcessName == "powershell")
                        .Select(p => { try { return p.ProcessName + ":" + p.Id + ":" + p.Threads.Count; } catch { return p.ProcessName + ":" + p.Id; } }));
                } catch (Exception e) { now = e.Message; }
                var dark = Environment.TickCount64 - Interlocked.Read(ref net);
                var line = phase + " | " + now + (dark > 12000 ? " | NO NETWORK for " + dark / 5000 * 5 + " s" : "");
                var bytes = Encoding.UTF8.GetBytes(DateTime.UtcNow.ToString("HH:mm:ss.fff") + " " + (line == last ? "=" : line) + "\n");
                last = line;
                to.Write(bytes, 0, bytes.Length); to.Flush(true);
                Thread.Sleep(250);
            }
        });
        writes.IsBackground = true; writes.Priority = ThreadPriority.Highest; writes.Start();
        var calls = new Thread(() => { while (true) {
            try {
                using (var s = new System.Net.Sockets.TcpClient()) { if (s.ConnectAsync("api.github.com", 443).Wait(5000)) { var was = Environment.TickCount64 - Interlocked.Exchange(ref net, Environment.TickCount64); if (was > 15000) Say("the network was gone for " + was / 1000 + " s in " + phase); } }
            } catch { }
            Thread.Sleep(3000);
        } });
        calls.IsBackground = true; calls.Start();
        var ends = new Thread(() => { bool asked = false; string told = ""; while (true) { Thread.Sleep(1000);
            var dark = Environment.TickCount64 - Interlocked.Read(ref net);
            if (dark < 5000) asked = false;
            if (dark > 20000 && !asked) { asked = true; try { Process.Start("powershell.exe", "-NoProfile -Command \"Get-NetAdapter | Restart-NetAdapter -Confirm:$false\""); } catch { } }
            if (For() > 30000 && told != phase && E("LONG") != "true") { told = phase; Say("STILL HERE after 30 s: " + phase); }
            if (dark > 120000) Fall(); } });
        ends.IsBackground = true; ends.Priority = ThreadPriority.Highest; ends.Start();
    }
}}
'@
}
function Set-Phase([string]$what) { [Watch.It]::Phase($what) }
[Watch.It]::Begin('C:\watch\seen.txt', 75)
