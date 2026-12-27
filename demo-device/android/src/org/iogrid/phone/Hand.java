package org.iogrid.phone;

import android.content.ClipData;
import android.content.ClipDescription;
import android.os.PersistableBundle;
import android.os.SystemClock;
import android.view.InputDevice;
import android.view.KeyCharacterMap;
import android.view.KeyEvent;
import android.view.MotionEvent;

/** Fingers and keys, as Android gets them from a real glass and a real keyboard. One thing after the other. */
final class Hand {
    private static final int FINGERS = 2;
    private static final int BY_KEYS = 200; // a longer text would take seconds
    private static final long READS = 80; // ms: some apps read the clipboard only after the key is over

    private final KeyCharacterMap keys = KeyCharacterMap.load(KeyCharacterMap.VIRTUAL_KEYBOARD);
    private final boolean[] down = new boolean[FINGERS];
    private final float[] x = new float[FINGERS];
    private final float[] y = new float[FINGERS];
    private long since;

    void touch(String phase, int finger, float toX, float toY) throws Exception {
        if (finger < 0 || finger >= FINGERS) {
            return;
        }
        x[finger] = toX;
        y[finger] = toY;
        int before = count();
        switch (phase) {
            case "down":
                if (down[finger]) {
                    send(MotionEvent.ACTION_MOVE);
                    return;
                }
                down[finger] = true;
                if (before == 0) {
                    since = SystemClock.uptimeMillis();
                    send(MotionEvent.ACTION_DOWN);
                } else {
                    send(MotionEvent.ACTION_POINTER_DOWN | place(finger) << MotionEvent.ACTION_POINTER_INDEX_SHIFT);
                }
                return;
            case "move":
                if (down[finger]) {
                    send(MotionEvent.ACTION_MOVE);
                }
                return;
            case "up":
                if (!down[finger]) {
                    return;
                }
                try {
                    send(before == 1 ? MotionEvent.ACTION_UP
                            : MotionEvent.ACTION_POINTER_UP | place(finger) << MotionEvent.ACTION_POINTER_INDEX_SHIFT);
                } finally {
                    down[finger] = false;
                }
                return;
            default:
        }
    }

    private int count() {
        int n = 0;
        for (boolean is : down) {
            n += is ? 1 : 0;
        }
        return n;
    }

    /** Where a finger stands in the row of those that are down. */
    private int place(int finger) {
        int n = 0;
        for (int i = 0; i < finger; i++) {
            n += down[i] ? 1 : 0;
        }
        return n;
    }

    private void send(int action) throws Exception {
        int n = count();
        MotionEvent.PointerProperties[] who = new MotionEvent.PointerProperties[n];
        MotionEvent.PointerCoords[] where = new MotionEvent.PointerCoords[n];
        for (int i = 0, k = 0; i < FINGERS; i++) {
            if (!down[i]) {
                continue;
            }
            who[k] = new MotionEvent.PointerProperties();
            who[k].id = i;
            who[k].toolType = MotionEvent.TOOL_TYPE_FINGER;
            where[k] = new MotionEvent.PointerCoords();
            where[k].x = x[i];
            where[k].y = y[i];
            where[k].pressure = 1;
            where[k].size = 1;
            k++;
        }
        MotionEvent event = MotionEvent.obtain(since, SystemClock.uptimeMillis(), action, n, who, where, 0, 0, 1, 1, 0, 0,
                InputDevice.SOURCE_TOUCHSCREEN, 0);
        try {
            Phone.inject(event, Phone.AT_ONCE);
        } finally {
            event.recycle();
        }
    }

    void key(int code, int held) throws Exception {
        press(code, held, Phone.AT_ONCE);
    }

    private void press(int code, int held, int mode) throws Exception {
        long now = SystemClock.uptimeMillis();
        for (int action : new int[] {KeyEvent.ACTION_DOWN, KeyEvent.ACTION_UP}) {
            Phone.inject(new KeyEvent(now, now, action, code, 0, held, KeyCharacterMap.VIRTUAL_KEYBOARD, 0, 0, InputDevice.SOURCE_KEYBOARD), mode);
        }
    }

    /**
     * Types a text: with the keys of an American keyboard when it has all of them, else through the clipboard, whole, so that it stays
     * together. Android has no key for a letter of another script. The text stays in the clipboard: it is the visitor's own.
     */
    void text(String text) throws Exception {
        KeyEvent[] all = text.length() > BY_KEYS ? null : keys.getEvents(text.toCharArray());
        if (all != null) {
            for (KeyEvent event : all) {
                Phone.inject(event, Phone.AT_ONCE);
            }
            return;
        }
        ClipData clip = ClipData.newPlainText("", text);
        PersistableBundle quiet = new PersistableBundle();
        quiet.putBoolean("com.android.systemui.SUPPRESS_CLIPBOARD_OVERLAY", true);
        quiet.putBoolean(ClipDescription.EXTRA_IS_SENSITIVE, true);
        clip.getDescription().setExtras(quiet);
        Phone.clip(clip);
        press(KeyEvent.KEYCODE_PASTE, 0, Phone.WHEN_DONE);
        SystemClock.sleep(READS); // the next text would take the place of this one
    }
}
