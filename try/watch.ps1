# Dot-sourced. Two threads of this process: one writes four times a second, straight to the disk, what the step does
# and which of our processes are there. The other one stops Windows itself with a memory dump when a phase lasts
# too long. What was seen is handed in after the next start of the machine (try/boot.ps1).
if (-not ('Watch.It' -as [type])) {
    Add-Type -TypeDefinition @'
using System; using System.Diagnostics; using System.IO; using System.Linq; using System.Runtime.InteropServices; using System.Text; using System.Threading;
namespace Watch {
public static class It {
    [DllImport("ntdll.dll")] static extern int RtlAdjustPrivilege(int privilege, bool on, bool thread, out bool before);
    [DllImport("ntdll.dll")] static extern int NtRaiseHardError(uint status, uint n, uint mask, IntPtr parameters, uint option, out uint response);
    static volatile string phase = "begins"; static long since = Environment.TickCount64; static int limit;
    public static void Phase(string what) { phase = what; Interlocked.Exchange(ref since, Environment.TickCount64); }
    static long For() { return Environment.TickCount64 - Interlocked.Read(ref since); }
    public static void Fall() { bool before; uint answer; RtlAdjustPrivilege(19, true, false, out before); NtRaiseHardError(0xC0000420, 0, 0, IntPtr.Zero, 6, out answer); }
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
                var line = phase + " | " + now;
                var bytes = Encoding.UTF8.GetBytes(DateTime.UtcNow.ToString("HH:mm:ss.fff") + " " + (line == last ? "=" : line) + "\n");
                last = line;
                to.Write(bytes, 0, bytes.Length); to.Flush(true);
                Thread.Sleep(250);
            }
        });
        writes.IsBackground = true; writes.Priority = ThreadPriority.Highest; writes.Start();
        var ends = new Thread(() => { while (true) { Thread.Sleep(1000); if (For() > limit * 1000L) Fall(); } });
        ends.IsBackground = true; ends.Priority = ThreadPriority.Highest; ends.Start();
    }
}}
'@
}
function Set-Phase([string]$what) { [Watch.It]::Phase($what) }
[Watch.It]::Begin('C:\watch\seen.txt', 75)
