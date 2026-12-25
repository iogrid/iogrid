package org.iogrid.phone;

import android.annotation.SuppressLint;
import android.app.ActivityManager;
import android.app.TaskInfo;
import android.content.ClipData;
import android.content.ComponentName;
import android.hardware.display.DisplayManager;
import android.hardware.display.VirtualDisplay;
import android.os.IBinder;
import android.view.InputEvent;
import android.view.Surface;

import java.lang.reflect.InvocationTargetException;
import java.lang.reflect.Method;
import java.util.List;

/**
 * What the user "shell" may ask Android 14 and an app may not: none of it is in the public interface, so it is called by its name.
 * The phone is this one version of Android (ADR 0007), so there is one way for each and no other to fall back to. Every name and its
 * arguments were read in the sources of Android 14 (frameworks/base, android-14.0.0_r29).
 */
@SuppressLint({"PrivateApi", "BlockedPrivateApi", "SoonBlockedPrivateApi", "DiscouragedPrivateApi"})
final class Phone {
    private static final int GLASS = 0; // the number of the one display
    private static final String SHELL = "com.android.shell";

    private static Object displays;
    private static Method displayInfo;
    private static Object tasks;
    private static Object programs;
    private static Object input;
    private static Method inject;

    private Phone() {}

    /** Width and height of the glass as it is held now. */
    static synchronized int[] size() throws Exception {
        if (displays == null) {
            Class<?> type = Class.forName("android.hardware.display.DisplayManagerGlobal");
            displayInfo = type.getMethod("getDisplayInfo", int.class);
            displays = type.getMethod("getInstance").invoke(null);
        }
        Object info = call(displayInfo, displays, GLASS);
        return new int[] {
            info.getClass().getField("logicalWidth").getInt(info), info.getClass().getField("logicalHeight").getInt(info)
        };
    }

    /** All that is on the glass goes into this surface, too. */
    static AutoCloseable mirror(int width, int height, Surface surface) throws Exception {
        Method create = DisplayManager.class.getMethod(
                "createVirtualDisplay", String.class, int.class, int.class, int.class, Surface.class);
        VirtualDisplay display = (VirtualDisplay) call(create, null, "iogrid", width, height, GLASS, surface);
        return display::release;
    }

    /** The activity that has the glass. */
    static synchronized String front() throws Exception {
        if (tasks == null) {
            tasks = Class.forName("android.app.ActivityTaskManager").getMethod("getService").invoke(null);
        }
        Object task = call(Class.forName("android.app.IActivityTaskManager").getMethod("getFocusedRootTaskInfo"), tasks);
        ComponentName top = task == null ? null : ((TaskInfo) task).topActivity;
        return top == null ? "-" : top.flattenToString();
    }

    /** Whether a process of this package is there. */
    static synchronized boolean runs(String name) throws Exception {
        if (programs == null) {
            programs = ActivityManager.class.getMethod("getService").invoke(null);
        }
        Object all = call(Class.forName("android.app.IActivityManager").getMethod("getRunningAppProcesses"), programs);
        for (Object one : (List<?>) all) {
            for (String p : ((ActivityManager.RunningAppProcessInfo) one).pkgList) {
                if (p.equals(name)) {
                    return true;
                }
            }
        }
        return false;
    }

    static final int AT_ONCE = 0;
    static final int WHEN_DONE = 2; // the app has had it

    static synchronized void inject(InputEvent event, int mode) throws Exception {
        if (input == null) {
            Class<?> type = Class.forName("android.hardware.input.InputManagerGlobal");
            inject = type.getMethod("injectInputEvent", InputEvent.class, int.class);
            input = type.getMethod("getInstance").invoke(null);
        }
        if (!(Boolean) call(inject, input, event, mode)) {
            throw new IllegalStateException("Android did not take it");
        }
    }

    /** Puts a text into the clipboard, as the shell, without the preview that Android shows for a copy. */
    static void clip(ClipData text) throws Exception {
        call(CLIPBOARD.type().getMethod("setPrimaryClip", ClipData.class, String.class, String.class, int.class, int.class),
                CLIPBOARD.service(), text, SHELL, null, 0, 0);
    }

    static void unclip() throws Exception {
        call(CLIPBOARD.type().getMethod("clearPrimaryClip", String.class, String.class, int.class, int.class),
                CLIPBOARD.service(), SHELL, null, 0, 0);
    }

    /** A service of Android that no class of ours may know. */
    private static final class Service {
        private final String name;
        private final String type;

        Service(String name, String type) {
            this.name = name;
            this.type = type;
        }

        Class<?> type() throws ClassNotFoundException {
            return Class.forName(type);
        }

        Object service() throws Exception {
            Object binder = Class.forName("android.os.ServiceManager").getMethod("getService", String.class).invoke(null, name);
            return Class.forName(type + "$Stub").getMethod("asInterface", IBinder.class).invoke(null, binder);
        }
    }

    private static final Service CLIPBOARD = new Service("clipboard", "android.content.IClipboard");

    private static Object call(Method method, Object of, Object... with) throws Exception {
        try {
            return method.invoke(of, with);
        } catch (InvocationTargetException e) {
            if (e.getCause() instanceof Exception) {
                throw (Exception) e.getCause();
            }
            throw e;
        }
    }
}
