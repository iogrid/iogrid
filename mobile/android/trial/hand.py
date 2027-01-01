"""A hand on the phone. hand.py see | tap <words>... | has <words>  (the first words that are on the screen count)"""
import re
import subprocess
import sys
import time


def screen():
    for _ in range(4):
        subprocess.run(["adb", "shell", "uiautomator", "dump", "/sdcard/look.xml"], capture_output=True, text=True, timeout=20)
        got = subprocess.run(["adb", "shell", "cat", "/sdcard/look.xml"], capture_output=True, text=True, timeout=20).stdout
        if "<node" in got:
            return got
        time.sleep(1)
    return ""


def nodes():
    for node in re.findall(r"<node [^>]*>", screen()):
        words = [w for w in re.findall(r' (?:text|content-desc)="([^"]*)"', node) if w]
        box = re.search(r'bounds="\[(-?\d+),(-?\d+)\]\[(-?\d+),(-?\d+)\]"', node)
        yield words, [int(n) for n in box.groups()]


what, wanted = sys.argv[1], sys.argv[2:]
if what == "above":  # hand.py above <word> <pixels>: a tap so far above the middle of a word; below 0: that line of the screen, at the left
    way = int(wanted[1])
    for words, (a, b, c, d) in nodes():
        if wanted[0] in words:
            x, y = (540, (b + d) // 2 - way) if way > 0 else (200, 200)
            subprocess.run(["adb", "shell", "input", "tap", str(x), str(y)])
            print("tap", x, y)
            sys.exit(0)
    sys.exit("nothing to tap above")
if what == "see":
    print(" | ".join(w for words, _ in nodes() for w in words))
    sys.exit(0)
for _ in range(6):
    seen = list(nodes())
    for want in wanted:
        for words, (a, b, c, d) in seen:
            if any(w.lower() == want.lower() or (want.endswith("*") and want[:-1].lower() in w.lower()) for w in words):
                if what == "tap":
                    subprocess.run(["adb", "shell", "input", "tap", str((a + c) // 2), str((b + d) // 2)])
                print(what, want, (a, b, c, d))
                sys.exit(0)
    time.sleep(1)
print("not on the screen:", wanted, "but:", [w for words, _ in seen for w in words][:40])
sys.exit(1)
