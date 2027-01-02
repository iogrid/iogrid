# The eyes and the hands of the person at the screen: it looks for the sign, clicks with the mouse, and takes pictures.
# switch-on-windows.ps1 and msi-on-windows.ps1 run it in the session of that person, one stage after the other. Plain ASCII.
param([string]$Stage, [string]$Package)
$here = Split-Path -Parent $PSScriptRoot
. (Join-Path $PSScriptRoot 'helpers.ps1')
$app = Join-Path $home_ 'iogrid-vpn-app.exe'
$pictures = Join-Path $dir 'pictures'
Add-Type -AssemblyName UIAutomationClient, UIAutomationTypes, WindowsBase, System.Drawing, System.Windows.Forms
Add-Type @'
using System;
using System.Runtime.InteropServices;
public static class Hand {
    [StructLayout(LayoutKind.Sequential)] public struct Box { public int Left, Top, Right, Bottom; }
    [StructLayout(LayoutKind.Sequential, CharSet = CharSet.Unicode)] struct Mode {
        [MarshalAs(UnmanagedType.ByValTStr, SizeConst = 32)] public string Device;
        public ushort Spec, Driver, Size, Extra; public uint Fields; public int X, Y; public uint Orientation, FixedOutput;
        public short Color, Duplex, YRes, TrueType, Collate;
        [MarshalAs(UnmanagedType.ByValTStr, SizeConst = 32)] public string Form;
        public ushort LogPixels; public uint Bits, Width, Height, Flags, Frequency, M1, M2, M3, M4, R1, R2, P1, P2;
    }
    [DllImport("user32.dll")] static extern bool SetProcessDpiAwarenessContext(IntPtr c);
    [DllImport("user32.dll")] static extern IntPtr SetThreadDpiAwarenessContext(IntPtr c);
    [DllImport("user32.dll")] static extern bool SetCursorPos(int x, int y);
    [DllImport("user32.dll")] static extern void mouse_event(uint f, uint x, uint y, uint d, UIntPtr e);
    [DllImport("user32.dll", CharSet = CharSet.Unicode)] static extern IntPtr FindWindow(string c, IntPtr t);
    [DllImport("user32.dll")] static extern bool IsWindowVisible(IntPtr h);
    [DllImport("user32.dll")] static extern bool GetWindowRect(IntPtr h, out Box b);
    [DllImport("user32.dll")] static extern IntPtr SendMessage(IntPtr h, uint m, IntPtr w, IntPtr l);
    [DllImport("user32.dll")] static extern int GetMenuItemCount(IntPtr m);
    [DllImport("user32.dll", CharSet = CharSet.Unicode)] static extern int GetMenuString(IntPtr m, uint i, System.Text.StringBuilder s, int n, uint f);
    [DllImport("user32.dll")] static extern bool GetMenuItemRect(IntPtr h, IntPtr m, uint i, out Box b);
    [DllImport("user32.dll")] public static extern bool IsIconic(IntPtr h);
    [DllImport("user32.dll")] public static extern bool ShowWindow(IntPtr h, int n);
    [DllImport("user32.dll")] public static extern IntPtr GetForegroundWindow();
    [DllImport("user32.dll")] static extern bool GetClientRect(IntPtr h, out Box b);
    [DllImport("dwmapi.dll")] static extern int DwmGetWindowAttribute(IntPtr h, int what, out Box b, int size);
    [DllImport("user32.dll")] public static extern uint GetDpiForWindow(IntPtr h);
    [DllImport("user32.dll", CharSet = CharSet.Unicode)] static extern IntPtr SendMessageTimeout(IntPtr h, uint m, IntPtr w, string l, uint f, uint t, out IntPtr r);
    [DllImport("user32.dll", CharSet = CharSet.Unicode)] static extern bool EnumDisplaySettings(string d, int n, ref Mode m);
    [DllImport("user32.dll", CharSet = CharSet.Unicode)] static extern int ChangeDisplaySettings(ref Mode m, uint f);
    [DllImport("user32.dll")] static extern int GetDisplayConfigBufferSizes(uint f, out uint p, out uint m);
    [DllImport("user32.dll")] static extern int QueryDisplayConfig(uint f, ref uint p, byte[] paths, ref uint m, byte[] modes, IntPtr t);
    [DllImport("user32.dll")] static extern int DisplayConfigSetDeviceInfo(byte[] packet);

    public static void Sharp() { SetProcessDpiAwarenessContext(new IntPtr(-4)); SetThreadDpiAwarenessContext(new IntPtr(-4)); }
    public static IntPtr Window(string name) { IntPtr h = FindWindow(name, IntPtr.Zero); return h != IntPtr.Zero && IsWindowVisible(h) ? h : IntPtr.Zero; }
    public static void Move(int x, int y) { SetCursorPos(x, y); }
    public static void Click(int x, int y, bool isRight) {
        SetCursorPos(x, y); System.Threading.Thread.Sleep(150);
        mouse_event(isRight ? 8u : 2u, 0, 0, 0, UIntPtr.Zero); System.Threading.Thread.Sleep(60); mouse_event(isRight ? 16u : 4u, 0, 0, 0, UIntPtr.Zero);
    }
    public static Box Frame(IntPtr h) { Box b; DwmGetWindowAttribute(h, 9, out b, 16); return b; }
    public static Box Whole(IntPtr h) { Box b; GetWindowRect(h, out b); return b; }
    static IntPtr Menu(IntPtr h) { return SendMessage(h, 0x1E1, IntPtr.Zero, IntPtr.Zero); } // MN_GETHMENU
    public static string[] Lines(IntPtr h) {
        IntPtr m = Menu(h); int n = GetMenuItemCount(m); string[] all = new string[n < 0 ? 0 : n];
        for (int i = 0; i < all.Length; i++) { System.Text.StringBuilder s = new System.Text.StringBuilder(200); GetMenuString(m, (uint)i, s, 200, 0x400); all[i] = s.ToString(); }
        return all;
    }
    public static bool Line(IntPtr h, int i) {
        Box b; IntPtr m = Menu(h); if (!GetMenuItemRect(h, m, (uint)i, out b) && !GetMenuItemRect(IntPtr.Zero, m, (uint)i, out b)) return false;
        Click((b.Left + b.Right) / 2, (b.Top + b.Bottom) / 2, false); return true;
    }
    public static Box Inside(IntPtr h) { Box b; GetClientRect(h, out b); return b; }
    public static void Colours() { IntPtr r; SendMessageTimeout(new IntPtr(0xffff), 0x1A, IntPtr.Zero, "ImmersiveColorSet", 2, 2000, out r); }
    public static string Size(uint width, uint height) {
        string all = ""; Mode m = new Mode(); m.Size = (ushort)Marshal.SizeOf(typeof(Mode)); Mode found = m; bool is_ = false;
        for (int i = 0; EnumDisplaySettings(null, i, ref m); i++) {
            string one = m.Width + "x" + m.Height; if (!all.Contains(one + " ")) all += one + " ";
            if (m.Width == width && m.Height == height && m.Bits == 32) { found = m; is_ = true; }
        }
        return all + (is_ ? "-> " + ChangeDisplaySettings(ref found, 1) : "-> has no such size");
    }
    // As the page "Display" of the settings does it. Windows has no public name for the call: -4, so many steps above what it advises.
    public static int Scale(int steps) {
        uint p, m; int rc = GetDisplayConfigBufferSizes(2, out p, out m); if (rc != 0) return rc;
        byte[] paths = new byte[72 * p], modes = new byte[64 * m], packet = new byte[24];
        rc = QueryDisplayConfig(2, ref p, paths, ref m, modes, IntPtr.Zero); if (rc != 0) return rc;
        BitConverter.GetBytes(-4).CopyTo(packet, 0); BitConverter.GetBytes(24).CopyTo(packet, 4); Array.Copy(paths, 0, packet, 8, 12); BitConverter.GetBytes(steps).CopyTo(packet, 20);
        return DisplayConfigSetDeviceInfo(packet);
    }
}
'@
[Hand]::Sharp()

function Within($seconds, $what) {
    $until = (Get-Date).AddSeconds($seconds)
    do { $r = & $what; if ($r) { return $r }; Start-Sleep -Milliseconds 200 } while ((Get-Date) -lt $until)
}
function Note($text) { Write-Host (Say $text) } # inside something whose answer is used
function Window_($name) { $h = [Hand]::Window($name); if ($h -ne [IntPtr]::Zero) { $h } }
function Panel_ { Window_ 'iogrid-vpn-panel' }
function Of($h) { [Windows.Automation.AutomationElement]::FromHandle($h) }
function All($from) { @($from.FindAll([Windows.Automation.TreeScope]::Descendants, [Windows.Automation.Condition]::TrueCondition)) }
# The one that somebody sees, in the bar or in the little window with the hidden ones. The button of the panel in the bar
# has the name of the program alone.
function Sign_ {
    foreach ($name in 'Shell_TrayWnd', 'TopLevelWindowForOverflowXamlIsland') {
        $h = Window_ $name
        if ($h) { $e = All (Of $h) | Where-Object { $_.Current.Name -like '*ioGrid VPN: *' -and -not $_.Current.IsOffscreen -and $_.Current.BoundingRectangle.Width -gt 0 } | Select-Object -First 1; if ($e) { return $e } }
    }
}
function Part_($id, $h = (Panel_)) { # of the page, by its id
    if (-not $h) { return }
    $c = New-Object Windows.Automation.PropertyCondition([Windows.Automation.AutomationElement]::AutomationIdProperty, $id)
    try { (Of $h).FindFirst([Windows.Automation.TreeScope]::Descendants, $c) } catch { }
}
function Title { $e = Part_ 'title'; if ($e) { $e.Current.Name } }
function Reads($words) { [bool](All (Of (Panel_)) | Where-Object { $_.Current.Name -like $words -and -not $_.Current.IsOffscreen } | Select-Object -First 1) } # anywhere on the page
function Press($e, [bool]$isRight = $false) {
    if (-not $e) { return $false }
    $r = $e.Current.BoundingRectangle
    [Hand]::Click([int]($r.X + $r.Width / 2), [int]($r.Y + $r.Height / 2), $isRight)
}
function Aside { $b = [Windows.Forms.Screen]::PrimaryScreen.Bounds; [Hand]::Move([int]($b.Width / 3), [int]($b.Height / 3)); Start-Sleep -Milliseconds 900 }
function Picture($name, $left, $top, $right, $bottom) {
    $s = [Windows.Forms.SystemInformation]::VirtualScreen
    [int]$left = [Math]::Max($left, $s.Left); [int]$top = [Math]::Max($top, $s.Top); [int]$right = [Math]::Min($right, $s.Right); [int]$bottom = [Math]::Min($bottom, $s.Bottom)
    $b = New-Object Drawing.Bitmap(($right - $left), ($bottom - $top))
    $g = [Drawing.Graphics]::FromImage($b); $g.CopyFromScreen($left, $top, 0, 0, $b.Size); $g.Dispose()
    $how = New-Object Drawing.Imaging.EncoderParameters(1); $how.Param[0] = New-Object Drawing.Imaging.EncoderParameter([Drawing.Imaging.Encoder]::Quality, [long]90)
    $jpeg = [Drawing.Imaging.ImageCodecInfo]::GetImageEncoders() | Where-Object { $_.MimeType -eq 'image/jpeg' }
    $b.Save((Join-Path $pictures "$name.jpg"), $jpeg, $how); $b.Dispose()
    Say "PICTURE $name, $($right - $left) x $($bottom - $top)"
}
function PictureOf($name, $h) { Aside; $b = [Hand]::Frame($h); Picture $name ($b.Left - 12) ($b.Top - 12) ($b.Right + 12) ($b.Bottom + 12) }
function PictureOfCorner($name) { Aside; $s = [Windows.Forms.SystemInformation]::VirtualScreen; $z = [Hand]::GetDpiForWindow((Window_ 'Shell_TrayWnd')) / 96; Picture $name ($s.Right - 520 * $z) ($s.Bottom - 64 * $z) $s.Right $s.Bottom }
$wrong = 0
function Check($what, $is) {
    if ($is) { Write-Output "ok $what"; return }
    Write-Output "WRONG $what"
    if (++$script:wrong -le 3) { $s = [Windows.Forms.SystemInformation]::VirtualScreen; Picture "wrong-$Stage-$wrong" $s.Left $s.Top $s.Right $s.Bottom }
}
# What the sign is called: the words that a screen reader says.
function Called { "$((Sign_).Current.Name)".Trim() }
function Says($state, $seconds) {
    $is = [bool](Within $seconds { (Called) -like "*ioGrid VPN: $state" })
    if ((Called) -ne "ioGrid VPN: $state") { Note "LOOK the sign is called '$(Called)'" } # the bar says before it what it said when it came there
    $is
}
function Menu_ {
    if (-not (Press (Within 20 { Sign_ }) $true) -and -not (Within 5 { Window_ '#32768' })) { Note 'LOOK no menu has come' }
    Window_ '#32768'
}
function Lines($menu) { if ($menu) { [Hand]::Lines($menu) } }
function Choose($words) {
    $m = Menu_
    if (-not $m) { return $false }
    $all = @(Lines $m)
    for ($i = 0; $i -lt $all.Count; $i++) { if ($all[$i] -like $words) { return [Hand]::Line($m, $i) } }
    Note "LOOK the menu has no '$words': $($all -join ' | ')"
    [Windows.Forms.SendKeys]::SendWait('{ESC}')
    $false
}
function Colours($isLight) {
    foreach ($n in 'AppsUseLightTheme', 'SystemUsesLightTheme') { Set-ItemProperty 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Themes\Personalize' -Name $n -Value ([int]$isLight) -Type DWord }
    [Hand]::Colours(); Start-Sleep 3
}
function On_ { # by the command
    foreach ($n in 1..3) { $said = & $vpn on 2>&1; if ($LASTEXITCODE -eq 0) { return $true }; Note "LOOK on: $said" }
    $false
}
function Switch_($state, $seconds) { # the one in the page
    if ((State) -eq $state) { Note "LOOK it is $state already"; return $false }
    Press (Within 20 { Part_ 'switch' }) | Out-Null
    Until $state $seconds
}
# The installer: each page is a window in the place of the one before.
function Page_ { Window_ 'MsiDialogCloseClass' }
function Seen_ { $h = Page_; if ($h) { @(All (Of $h) | Where-Object { -not $_.Current.IsOffscreen -and $_.Current.Name }) } }
function Front { ((All (Of ([Hand]::GetForegroundWindow())) | ForEach-Object { $_.Current.Name } | Where-Object { $_ }) -join ' | ') }
# The letter between "Don" and "t" is not the one of the keyboard.
function InFront($name) { Press (All (Of ([Hand]::GetForegroundWindow())) | Where-Object { $_.Current.Name -like $name.Replace("'", '?') -and $_.Current.BoundingRectangle.Width -gt 0 } | Select-Object -First 1) | Out-Null }
function Words { ((Seen_ | ForEach-Object { $_.Current.Name }) -join ' | ') }
# A click at its title brings it before the panel, which may lie over its buttons.
function Page($words, $seconds) {
    $came = Within $seconds { $w = Words; if ($w -like "*$words*") { 'it' } elseif ($w -like '*Files in Use*') { 'in use' } }
    if ($came -eq 'in use') { Note "LOOK Windows Installer stops: $(Words)"; Button 'Ignore' | Out-Null }
    if ($came -ne 'it') { return $false }
    $b = [Hand]::Frame((Page_)); [Hand]::Click($b.Left + 60, $b.Top + 14, $false); $true
}
function Keys($keys) { [Windows.Forms.SendKeys]::SendWait($keys); Start-Sleep -Milliseconds 700 }
# A window of PowerShell in front, and the line pasted into it.
function Paste($line) {
    $h = Within 40 { $w = [Hand]::GetForegroundWindow(); if ((Front) -cmatch 'Windows PowerShell|powershell\.exe') { $w } } # "Open PowerShell" is in the installer too
    if (-not $h) { Note "LOOK no PowerShell came, in front lies: $(Front)"; return }
    Start-Sleep 4; [Windows.Forms.Clipboard]::SetText($line)
    Keys '^v'; Keys '{ENTER}'
    $h
}
function Button($name) { Press (Within 10 { Seen_ | Where-Object { $_.Current.Name -eq $name -and $_.Current.IsEnabled } | Select-Object -First 1 }) }
function Open_($more = '') { Start-Process msiexec.exe "/i `"$Package`" $more" }
# The bar and the desktop of this person. Somebody else who is signed in has their own.
function Bar_ { @(Get-Process explorer -ErrorAction SilentlyContinue | Where-Object { $_.SessionId -eq [Diagnostics.Process]::GetCurrentProcess().SessionId }) }
function App_ { @(Get-Process iogrid-vpn-app -ErrorAction SilentlyContinue | Where-Object { $_.SessionId -eq [Diagnostics.Process]::GetCurrentProcess().SessionId }) }

New-Item -ItemType Directory -Force $pictures | Out-Null
switch ($Stage) {
    'sign-in' { # our server is played, and the service asks it too
        $played, $session = $env:IOGRID_VPN_SERVER, "$env:LOCALAPPDATA\ioGrid VPN\session"
        function Enter_ { # the address, and then the code
            Press (Within 10 { Part_ 'email' }) | Out-Null
            Keys '^a'; Keys "$email{ENTER}"
            if (-not (Within 20 { (Title) -eq 'Enter the code' })) { Note "LOOK its title is '$(Title)'"; return $false }
            Keys '123456'
            [bool](Within 30 { (Title) -eq 'Where to?' })
        }
        Check 'the desktop is there' ([bool](Within 150 { Window_ 'Shell_TrayWnd' }))
        Check 'it is the played server that is asked' ($played -and (Happens 'given'))
        Start-Process $app
        Check 'nobody is signed in: the window asks for the email' ([bool](Within 90 { (Title) -eq 'Sign in' -and (Part_ 'email') }))
        Start-Sleep 4; PictureOf 'sign-in-email' (Panel_)
        Press (Part_ 'email') | Out-Null
        Keys 'somebody{ENTER}'
        Check 'that is no address: it says so' ([bool](Within 10 { Reads 'That is not an email address.' }))
        Keys '^a'; Keys "$email{ENTER}"
        Check 'it asks for the code' ([bool](Within 20 { (Title) -eq 'Enter the code' }))
        [Windows.Forms.SendKeys]::SendWait('%{F4}'); Start-Sleep 2; Start-Process $app
        Check 'the window was closed meanwhile: it still does' ([bool](Within 40 { (Title) -eq 'Enter the code' }))
        Press (Within 10 { Part_ 'digits' }) | Out-Null
        Keys '000000'
        Check 'a wrong code: it says so' ([bool](Within 10 { Reads 'That is not the code.*' }))
        PictureOf 'sign-in-wrong-code' (Panel_)
        Keys '^a'; Keys '123456'
        Check 'then the switch is there' ([bool](Within 30 { (Title) -eq 'Where to?' }))
        Check 'and the 2 GRID' ([bool](Within 10 { Reads '*2 GRID*' }))
        PictureOf 'signed-in' (Panel_)
        $s = Status; Check 'the service has its key' ($s.signed_in -and $s.device)
        Check 'nobody reads the sign-in' (-not (Readable $session $email, 'renews-', 'opens-'))

        Check 'the GRID is used up' (Happens 'used-up')
        Press (Part_ 'switch') | Out-Null
        Check 'it says so' ([bool](Within 40 { (Title) -eq 'Your GRID is used up' }))
        PictureOf 'used-up' (Panel_)
        Check 'there is some again, and this computer is signed out on another device' ((Happens 'given') -and (Happens 'signed-out'))
        Press (Part_ 'switch') | Out-Null
        Check 'it asks for the email again' ([bool](Within 40 { (Title) -eq 'Sign in' }))
        Check 'and says why' ([bool](Within 5 { Reads '*This computer was signed out*' }))
        PictureOf 'signed-out' (Panel_)

        Check 'signed in again' (Enter_)
        Press (Within 10 { Part_ 'to-account' }) | Out-Null
        Check 'the account says who it is' ([bool](Within 10 { Reads "*$email*" }))
        PictureOf 'account' (Panel_)
        Press (Within 5 { Part_ 'leave' }) | Out-Null
        Press (Within 5 { Part_ 'leave-yes' }) | Out-Null
        Check 'signed out: it asks for the email' ([bool](Within 30 { (Title) -eq 'Sign in' }))
        Check 'and nothing of the sign-in is left' (-not (Status).signed_in -and -not (Test-Path $session))
        & $app end | Out-Null
        Check 'the window ends' ([bool](Within 20 { (App_).Count -eq 0 }))
    }
    'first' {
        Check 'the desktop is there' ([bool](Within 150 { Window_ 'Shell_TrayWnd' }))
        Say "LOOK the sizes of this screen: $([Hand]::Size(1920, 1080))"
        Colours $true
        Start-Process $app '--sign'
        $known = Within 60 { Get-ChildItem 'HKCU:\Control Panel\NotifyIconSettings' -ErrorAction SilentlyContinue | Where-Object { $_.GetValue('ExecutablePath') -like '*iogrid-vpn-app.exe' } }
        Check 'Windows knows the sign' ([bool]$known)
        Start-Sleep 3
        Check 'the panel stays closed at the sign-in' (-not (Panel_))
        $isSeen = [bool](Sign_)
        Say "LOOK without anybody's help the sign is $(if ($isSeen) { 'in the bar' } else { 'among the hidden ones, behind the arrow' })"
        if (-not $isSeen) {
            $arrow = All (Of (Window_ 'Shell_TrayWnd')) | Where-Object { $_.Current.Name -like '*hidden icons*' } | Select-Object -First 1
            Press $arrow | Out-Null
            Check 'there it is' ([bool](Within 10 { Sign_ }))
            $h = Window_ 'TopLevelWindowForOverflowXamlIsland'
            if ($h) { PictureOf 'sign-hidden' $h }
            Press $arrow | Out-Null
            $known | ForEach-Object { Set-ItemProperty $_.PSPath -Name IsPromoted -Value 1 -Type DWord }
            if (-not (Within 10 { Sign_ })) { Bar_ | Stop-Process -Force; Start-Sleep 5 }
        }
        $sign = Within 60 { Sign_ }
        Check 'the sign is in the bar' ([bool]$sign)
        if (-not $sign) { Show (All (Of (Window_ 'Shell_TrayWnd')) | ForEach-Object { "$($_.Current.ClassName) '$($_.Current.Name)'" }); break }
        Check "it says: $(Called)" (Says 'off' 5)
        PictureOfCorner 'sign-off'

        $began = Get-Date
        Press $sign | Out-Null
        Check 'a click shows the panel' ([bool](Within 40 { Panel_ }))
        $title = Within 40 { Title }
        Say "the page is there after $(Since $began)"
        Check "its title: $title" ($title -eq 'Where to?')
        if (-not $title) { Show (All (Of (Panel_)) | ForEach-Object { "$($_.Current.ClassName) '$($_.Current.Name)' $($_.Current.AutomationId)" }) }
        $b = [Hand]::Inside((Panel_)); $z = [Hand]::GetDpiForWindow((Panel_)) / 96
        $whole = [Hand]::Whole((Panel_)); $free = [Windows.Forms.Screen]::PrimaryScreen.WorkingArea
        Check "its size: $($b.Right) x $($b.Bottom) at $z, on a screen with room for $($free.Height)" ($b.Right -eq 320 * $z -and ($b.Bottom -eq 620 * $z -or $whole.Bottom - $whole.Top -eq $free.Height))
        Start-Sleep 4; PictureOf 'panel-light-off' (Panel_)
        [Windows.Forms.SendKeys]::SendWait('%{F4}')
        Check 'Alt+F4 closes it' ([bool](Within 5 { -not (Panel_) }))
        Check 'and ends nothing' ((App_).Count -eq 1 -and [bool](Sign_))

        $m = Menu_
        Check 'a right click shows the menu' ([bool]$m)
        Say "its lines: $((Lines $m) -join ' | ')"
        PictureOf 'menu-light-off' $m
        [Windows.Forms.SendKeys]::SendWait('{ESC}'); Start-Sleep 1
        Check 'Escape closes it' (-not (Window_ '#32768'))
        Check 'switched on by the command: the sign follows' ((On_) -and (Says 'on' 8))
        & $vpn off | Out-Null
        Check 'and off' (Says 'off' 8)
        $began = Get-Date
        Check '"Switch on" in it' ((Choose 'Switch on') -and (Until 'on' 60)); Say "after $(Since $began)"
        Check 'the sign says so' (Says 'on' 10)
        PictureOfCorner 'sign-on'
        $place = (Status).place
        $m = Menu_; $lines = @(Lines $m)
        Say "its lines now: $($lines -join ' | ')"
        Check 'it says where' ($lines[0] -like 'You are in *')
        PictureOf 'menu-light-on' $m
        [Windows.Forms.SendKeys]::SendWait('{ESC}'); Start-Sleep 1

        Press (Sign_) | Out-Null
        Check 'the panel says so' ([bool](Within 40 { (Title) -like 'You are in *' }))
        Start-Sleep 4; PictureOf 'panel-light-on' (Panel_)
        $first = Panel_; $process = (App_).Id
        [Hand]::ShowWindow($first, 6) | Out-Null; Start-Sleep 1
        Start-Process $app; Start-Sleep 3
        Check 'started once more: the same program, its window in front' ((App_).Count -eq 1 -and (App_).Id -eq $process -and (Panel_) -eq $first -and -not [Hand]::IsIconic($first) -and [Hand]::GetForegroundWindow() -eq $first)
        Check '"Choose a place" in the menu' ((Choose 'Choose a place*') -and [bool](Within 20 { $e = Part_ 'search'; $e -and -not $e.Current.IsOffscreen }))
        Check 'still one window' ((Panel_) -eq $first)
        Start-Sleep 2; PictureOf 'places-light' (Panel_)
        [Windows.Forms.SendKeys]::SendWait('{ESC}')
        Check 'Escape goes back' ([bool](Within 5 { (Title) -like 'You are in *' }))
        Check 'the switch in the panel: off' (Switch_ 'off' 20)

        Colours $false
        Check 'and on' (Switch_ 'on' 60)
        Start-Sleep 4; PictureOf 'panel-dark-on' (Panel_)
        $m = Menu_; PictureOf 'menu-dark-on' $m; [Windows.Forms.SendKeys]::SendWait('{ESC}')

        $browser = @(Get-CimInstance Win32_Process -Filter "Name='msedgewebview2.exe'" | Where-Object { $_.CommandLine -like '*iogrid-vpn-app*' -and $_.CommandLine -notlike '*--type=*' })
        Say "LOOK the browser of the window: $($browser.Count) process, $([int]((Get-Process msedgewebview2 | Measure-Object WorkingSet64 -Sum).Sum / 1MB)) MB with its helpers; ours: $([int]((App_).WorkingSet64 / 1MB)) MB"
        $browser | ForEach-Object { Stop-Process -Id $_.ProcessId -Force }
        Start-Sleep 2
        Check 'its browser ends by itself: the window comes back' ([bool](Within 40 { (Title) -like 'You are in *' }))
        $bars = @((Bar_).Id)
        Bar_ | Stop-Process -Force
        Start-Sleep 4
        Check 'the bar starts anew' ([bool](Within 60 { Bar_ | Where-Object { $bars -notcontains $_.Id } }))
        Check 'the sign is there again' (Says 'on' 60)
        # A small screen takes no other scale while somebody is there. Then the next sign-in has it.
        $was = [Hand]::Inside((Panel_)); $from = [Hand]::GetDpiForWindow((Panel_))
        $rc = [Hand]::Scale(2); Start-Sleep 4
        $b = [Hand]::Inside((Panel_)); $z = [Hand]::GetDpiForWindow((Panel_)) / 96
        if ($z -eq 1) { Say "LOOK this screen stays at 100 %: $rc" }
        else { Check "the open window grows with the screen: from $($was.Right) x $($was.Bottom) to $($b.Right) x $($b.Bottom) at $z" ($b.Right -eq 320 * $z -and $b.Bottom -eq [Math]::Floor($was.Bottom * $z * 96 / $from)); PictureOf 'panel-dark-grown' (Panel_) }
        Set-ItemProperty 'HKCU:\Control Panel\Desktop' -Name LogPixels -Value 144 -Type DWord
        Set-ItemProperty 'HKCU:\Control Panel\Desktop' -Name Win8DpiScaling -Value 1 -Type DWord
    }
    'closed' { # with the VPN on, in a network that Windows calls public
        if (-not (Panel_)) { Start-Process $app }
        $button = Within 60 { $e = Part_ 'settings'; if ($e -and -not $e.Current.IsOffscreen) { $e } }
        Check "the panel says that printers and disks are closed, with the way out: $(if ($button) { $button.Current.Name })" ([bool]$button)
        PictureOf 'panel-closed' (Panel_)
        $h = Panel_; Press (Within 5 { Part_ 'settings' }) | Out-Null
        $page = Within 60 { $w = [Hand]::GetForegroundWindow(); if ($w -ne [IntPtr]::Zero -and $w -ne $h -and (Of $w).Current.Name -like '*Settings*') { $w } }
        Check 'it opens the settings of Windows' ([bool]$page)
        if (-not $page) { Say "LOOK in front is '$((Of ([Hand]::GetForegroundWindow())).Current.Name)'"; break }
        $private = Within 20 { All (Of $page) | Where-Object { $_.Current.Name -like '*Private network*' } | Select-Object -First 1 }
        Check 'there is "Private network"' ([bool]$private)
        if (-not $private) { Say "LOOK its words: $((All (Of $page) | ForEach-Object { $_.Current.Name } | Where-Object { $_ }) -join ' | ')" }
        PictureOf 'settings-of-windows' $page
        [Windows.Forms.SendKeys]::SendWait('%{F4}')
    }
    'own' { # it is called private now
        Check 'the line is gone' ([bool](Within 30 { $e = Part_ 'settings'; -not $e -or $e.Current.IsOffscreen }) -and [bool](Title))
    }
    'browser' { # without WebView2
        Start-Process $app
        $edge = Within 120 { Get-Process msedge -ErrorAction SilentlyContinue | Where-Object { $_.MainWindowTitle -like 'ioGrid VPN*' } | Select-Object -First 1 }
        Check 'the panel comes in the browser' ([bool]$edge)
        if (-not $edge) {
            Show (Get-Process | Where-Object { $_.MainWindowTitle } | ForEach-Object { "$($_.Name) '$($_.MainWindowTitle)'" })
            Show (Get-CimInstance Win32_Process -Filter "Name='msedge.exe'" | ForEach-Object { ("$($_.CreationDate.ToString('HH:mm:ss')) $($_.CommandLine)" -replace '#\S+', '#...') }) 12
            break
        }
        $title = Within 30 { $e = Part_ 'title' $edge.MainWindowHandle; if ($e) { $e.Current.Name } }
        Check "it has its answers: $title" ($title -like 'You are in *')
        PictureOf 'panel-in-the-browser' $edge.MainWindowHandle
        Press (Within 20 { Part_ 'switch' $edge.MainWindowHandle }) | Out-Null
        Check 'its switch: off' (Until 'off' 20)
    }
    'second' { # after another sign-in, where nobody has started anything
        Check 'the sign comes by itself' ([bool](Within 120 { Sign_ }))
        Start-Sleep 5
        Check 'and the panel does not' (-not (Panel_))
        Press (Sign_) | Out-Null
        $title = Within 60 { Title }
        $b = [Hand]::Inside((Panel_)); $z = [Hand]::GetDpiForWindow((Panel_)) / 96
        Check "the panel: '$title', $($b.Right) x $($b.Bottom) at $z" ($title -eq 'Where to?' -and $b.Right -eq 320 * $z)
        Start-Sleep 4; PictureOf 'panel-dark-off-150' (Panel_)
        PictureOfCorner 'sign-off-150'
        Check '"Switch on"' ((Choose 'Switch on') -and (Until 'on' 60))
        $m = Menu_; PictureOf 'menu-dark-on-150' $m; [Windows.Forms.SendKeys]::SendWait('{ESC}'); Start-Sleep 1
        Check '"Switch off and quit"' ((Choose 'Switch off and quit') -and [bool](Within 20 { (App_).Count -eq 0 }))
        Check 'the VPN is off, and no window is left' ((State) -eq 'off' -and -not (Panel_) -and -not (Sign_))
    }
    'msi-warning' { # as a browser leaves it: with a note that it is from the internet
        Set-Content $Package -Stream Zone.Identifier @('[ZoneTransfer]', 'ZoneId=3')
        Start-Process explorer.exe "`"$Package`""
        $until = (Get-Date).AddSeconds(45)
        do { Start-Sleep 1; $h = [Hand]::GetForegroundWindow(); $words = Front } while ((Get-Date) -lt $until -and $words -notmatch 'publisher|protected|ioGrid')
        Say "LOOK what Windows says of a package without a signature: $words"
        Start-Sleep 2; PictureOf 'msi-warning' $h
        if ($words -match 'More info') {
            InFront 'More info'; Start-Sleep 2
            Say "LOOK after More info: $(Front)"
            PictureOf 'msi-warning-more' $h
            InFront "Don't run"
        } else { [Windows.Forms.SendKeys]::SendWait('{ESC}') }
        Check 'it is closed' ([bool](Within 10 { (Front) -notmatch 'publisher|protected' }))
    }
    'line' { # a person who is an administrator, in a window without the rights of one
        $before = 0
        if (Test-Path $app) { # then it is an update, with the panel open
            Start-Process $app
            Check 'the panel is open before' ([bool](Within 60 { Title }))
            $before = (App_).Id
        }
        Start-Process powershell.exe '-NoExit'
        $h = Paste "`$env:IOGRID_RELEASE_URL='http://127.0.0.1:8765'; iwr -useb http://127.0.0.1:8765/vpn-win | iex"
        Check 'its sign comes' ([bool](Within 150 { (App_).Count -eq 1 -and (App_).Id -ne $before }))
        Start-Sleep 5; if ($h) { PictureOf "line$(if ($before) { '-update' })" $h }
        Check 'the VPN is as it was before' (Until $(if ($before) { 'on' } else { 'off' }) 60)
        Check 'it leaves no file of its own' (-not (Get-ChildItem ([IO.Path]::GetTempPath()) -Filter 'ioGrid VPN.*'))
        Keys 'exit{ENTER}'
    }
    'msi-old' { # the line would bring the real ioGrid, so it gets another address
        Open_ 'UPDATECOMMAND="iwr -useb http://127.0.0.1:8765/updated | iex"'
        Check 'beside an older ioGrid: "Update ioGrid first"' (Page 'Update ioGrid first' 60)
        Say "its words: $(Words)"
        [Windows.Forms.Clipboard]::Clear(); Keys '^c'; $line = [Windows.Forms.Clipboard]::GetText()
        PictureOf 'msi-old' (Page_)
        Check "the line is marked, and to copy: '$line'" ($line -eq 'iwr -useb http://127.0.0.1:8765/updated | iex')
        Button 'Open PowerShell' | Out-Null
        $h = Paste $line; if ($h) { PictureOf 'msi-old-powershell' $h }
        Check 'the line does it' ([bool](Within 40 { Test-Path "$dir\updated.txt" }))
        Keys 'exit{ENTER}'
        Check 'the page is still there' (Page 'Update ioGrid first' 10)
        Button 'Close' | Out-Null
        Check 'and closes without another one' ([bool](Within 20 { -not (Page_) }))
    }
    'msi-first' {
        Open_
        Check 'the first page' (Page 'Agree and install' 60)
        Say "its words: $(Words)"
        PictureOf 'msi-first' (Page_)
        $began = Get-Date
        Button 'Agree and install' | Out-Null
        Check 'the last page' (Page 'Look beside the clock' 120); Say "after $(Since $began)"
        PictureOf 'msi-done' (Page_)
        Check 'the VPN is off' ((State) -eq 'off')
        Button 'Finish' | Out-Null
        Check '"Finish" opens the panel, where one signs in' ([bool](Within 60 { (Title) -eq 'Sign in' }))
        Check 'one program has the sign and the panel' ((App_).Count -eq 1)
        Start-Sleep 3; PictureOf 'msi-panel' (Panel_)
        $known = Within 30 { Get-ChildItem 'HKCU:\Control Panel\NotifyIconSettings' -ErrorAction SilentlyContinue | Where-Object { $_.GetValue('ExecutablePath') -like '*iogrid-vpn-app.exe' } }
        Check 'Windows knows the sign' ([bool]$known)
    }
    'msi-update' { # with the panel open, and the VPN on where there is a test account
        Check 'the panel is open before' ([bool](Panel_))
        $before = (App_).Id
        Open_
        Check 'the first page' (Page 'Agree and install' 60)
        $began = Get-Date
        Button 'Agree and install' | Out-Null
        Check 'the last page' (Page 'Look beside the clock' 120); Say "after $(Since $began)"
        Check 'the switch is a new one' ((App_).Count -eq 1 -and (App_).Id -ne $before)
        Press (Within 10 { Seen_ | Where-Object { $_.Current.Name -eq 'Open ioGrid VPN' } | Select-Object -First 1 }) | Out-Null
        Button 'Finish' | Out-Null
        Start-Sleep 5
        Check 'without the tick the panel stays closed' (-not (Panel_) -and (App_).Count -eq 1)
    }
    'msi-away' { # with the panel open, and the VPN on where there is a test account
        $was = State
        Start-Process $app
        Check 'the panel is open before' ([bool](Within 60 { Title }))
        Open_
        Check 'the package knows that it is there' (Page 'ioGrid VPN is on this computer' 60)
        Button 'Repair' | Out-Null
        Check "`"Repair`" repairs it, and the VPN is $was as before" ((Page 'is repaired' 120) -and (Until $was 60) -and (App_).Count -eq 1)
        Button 'Finish' | Out-Null
        Start-Process $app
        Check 'the panel is open again' ([bool](Within 60 { Title }))
        Open_
        Page 'ioGrid VPN is on this computer' 60 | Out-Null
        Say "its words: $(Words)"
        PictureOf 'msi-there' (Page_)
        $began = Get-Date
        Button 'Remove' | Out-Null
        Check 'the last page' (Page 'gone from this computer' 60); Say "after $(Since $began)"
        PictureOf 'msi-gone' (Page_)
        Button 'Finish' | Out-Null
        Check 'no sign, no panel' ((App_).Count -eq 0 -and -not (Panel_))
    }
    'again' {
        Start-Process $app
        Say "LOOK it is started; its window: $([bool](Within 20 { Panel_ }))"
        Check 'the panel is open' ([bool](Within 60 { Title }))
    }
}
