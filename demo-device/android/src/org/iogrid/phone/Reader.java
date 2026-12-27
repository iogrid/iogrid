package org.iogrid.phone;

import android.accessibilityservice.AccessibilityServiceInfo;
import android.annotation.SuppressLint;
import android.app.UiAutomation;
import android.graphics.Rect;
import android.graphics.Region;
import android.graphics.RegionIterator;
import android.os.Looper;
import android.text.InputType;
import android.view.accessibility.AccessibilityNodeInfo;
import android.view.accessibility.AccessibilityWindowInfo;

import org.json.JSONArray;
import org.json.JSONException;
import org.json.JSONObject;

import java.util.concurrent.TimeoutException;

/**
 * Reads the texts on the glass, for a program that uses the phone of its owner (docs/contracts/demo-v1, "What is on the glass now"). An app
 * tells them to Android for people who hear their phone, and the shell may ask as they do: "uiautomator dump" does the same, and starts a
 * program for each look. The names were read in the sources of Android 14 (UiAutomationShellWrapper.java, UiAutomation.java,
 * AccessibilityWindowInfo.java).
 *
 * <p>Nothing of this happens before somebody asks: an app can see that its texts are read. What a password field holds is left out here, so it
 * never gets out of the phone as a text.
 */
final class Reader {
    private static final int MOST = 1500; // things on one glass
    private static final int LONGEST = 1000; // characters of one of them
    private static final int DEEPEST = 120;

    private UiAutomation automation;

    /**
     * The window that has the glass, and before it each one that lies over it, from the top down: a menu, or the bar with Copy and Paste. Of the
     * keyboard only where it is.
     *
     * <pre>{"w": 720, "h": 1280, "cut": false, "cursor": true, "windows": [
     *   {"k": true, "at": [[0, 660, 720, 1184]]}, {"at": [[0, 0, 720, 1280]], "all": [...]}]}</pre>
     *
     * "at" is where a finger is for the window, and in "all" each thing stands behind the one that it is in. "cursor": a field has it.
     */
    String read() throws Exception {
        if (automation == null) {
            automation = connect();
        }
        automation.clearCache(); // what was read before may have changed without a word
        AccessibilityNodeInfo root = null;
        for (int i = 0; i < 5 && root == null; i++) { // between two windows there is none
            if (i > 0) {
                Thread.sleep(100);
            }
            root = automation.getRootInActiveWindow();
        }
        if (root == null) {
            throw new IllegalStateException("no window has the glass");
        }
        int[] size = Phone.size();
        Look look = new Look(new Rect(0, 0, size[0], size[1]));
        JSONArray windows = new JSONArray();
        boolean below = false;
        for (AccessibilityWindowInfo one : automation.getWindows()) { // the one on top is the first
            if (one.getId() == root.getWindowId()) {
                windows.put(look.window(one, root));
                below = true;
            } else if (one.getType() == AccessibilityWindowInfo.TYPE_INPUT_METHOD) {
                windows.put(look.window(one, null).put("k", true));
            } else if (!below && one.getType() == AccessibilityWindowInfo.TYPE_APPLICATION) {
                AccessibilityNodeInfo first = one.getRoot();
                if (first != null) { // else it is just going
                    windows.put(look.window(one, first));
                }
            }
        }
        if (!below) { // Android does not know it as a window yet
            windows.put(look.window(null, root));
        }
        return new JSONObject().put("w", size[0]).put("h", size[1]).put("cut", !look.whole).put("cursor", look.cursor).put("windows", windows).toString();
    }

    @SuppressLint({"PrivateApi", "BlockedPrivateApi"})
    private static UiAutomation connect() throws Exception {
        Class<?> way = Class.forName("android.app.IUiAutomationConnection");
        Object connection = Class.forName("android.app.UiAutomationConnection").getConstructor().newInstance();
        UiAutomation made = UiAutomation.class.getConstructor(Looper.class, way).newInstance(Looper.myLooper(), connection);
        // What its owner has switched on for himself, to hear his phone for example, goes on.
        UiAutomation.class.getMethod("connect", int.class).invoke(made, UiAutomation.FLAG_DONT_SUPPRESS_ACCESSIBILITY_SERVICES);
        AccessibilityServiceInfo wants = made.getServiceInfo();
        wants.flags |= AccessibilityServiceInfo.FLAG_RETRIEVE_INTERACTIVE_WINDOWS; // else Android names no window but the one that has the glass
        made.setServiceInfo(wants);
        try {
            made.waitForIdle(300, 1500); // an app begins to tell its texts only now
        } catch (TimeoutException moves) {
            // Something moves all the time. It is read as it is.
        }
        return made;
    }

    /** One look at all windows. */
    private static final class Look {
        private final Rect glass;
        private int things;
        boolean whole = true; // false: there was more
        boolean cursor;

        Look(Rect glass) {
            this.glass = glass;
        }

        JSONObject window(AccessibilityWindowInfo info, AccessibilityNodeInfo root) throws JSONException {
            JSONArray at = new JSONArray();
            if (info != null) {
                Region region = new Region();
                info.getRegionInScreen(region);
                Rect part = new Rect();
                for (RegionIterator parts = new RegionIterator(region); parts.next(part); ) {
                    if (part.intersect(glass)) {
                        at.put(box(part));
                    }
                }
            }
            JSONObject one = new JSONObject().put("at", at);
            if (root != null) {
                JSONArray all = new JSONArray();
                add(all, root, -1, 0);
                one.put("all", all);
            }
            return one;
        }

        @SuppressWarnings("deprecation") // isChecked: Android 14 has nothing else
        private void add(JSONArray all, AccessibilityNodeInfo node, int in, int deep) throws JSONException {
            if (things >= MOST || deep > DEEPEST) {
                whole = false;
                return;
            }
            cursor |= node.isEditable() && node.isFocused(); // also when it is just not on the glass
            Rect box = new Rect();
            node.getBoundsInScreen(box);
            if (!node.isVisibleToUser() || !box.intersect(glass)) {
                return;
            }
            boolean secret = node.isPassword() || forPassword(node.getInputType());
            StringBuilder is = new StringBuilder();
            is.append(node.isClickable() || node.isLongClickable() ? "p" : "").append(node.isEditable() ? "e" : "").append(node.isCheckable() ? "c" : "");
            is.append(node.isChecked() ? "o" : "").append(node.isFocused() ? "f" : "").append(secret ? "s" : "").append(node.isEnabled() ? "" : "d");
            JSONObject one = new JSONObject().put("p", in).put("c", text(node.getClassName())).put("i", is.toString()).put("b", box(box));
            if (!secret && !node.isShowingHintText()) {
                put(one, "t", node.getText());
                put(one, "s", selected(node));
            }
            put(one, "d", secret ? null : node.getContentDescription());
            put(one, "h", node.getHintText());
            put(one, "n", node.getViewIdResourceName());
            if (node.getDrawingOrder() > 0) {
                one.put("z", node.getDrawingOrder());
            }
            int here = all.length();
            all.put(one);
            things++;
            for (int i = 0; i < node.getChildCount() && whole; i++) {
                AccessibilityNodeInfo child = node.getChild(i);
                if (child != null) {
                    add(all, child, here, deep + 1);
                }
            }
        }
    }

    private static JSONArray box(Rect is) {
        return new JSONArray().put(is.left).put(is.top).put(is.right).put(is.bottom);
    }

    private static CharSequence selected(AccessibilityNodeInfo node) {
        CharSequence text = node.getText();
        int from = Math.min(node.getTextSelectionStart(), node.getTextSelectionEnd());
        int to = Math.max(node.getTextSelectionStart(), node.getTextSelectionEnd());
        return text == null || from < 0 || to > text.length() ? null : text.subSequence(from, to);
    }

    /** Many apps have an eye beside the field that shows what is in it. Then it is a password no more for Android, but its keyboard is still one for that. */
    private static boolean forPassword(int type) {
        int is = type & (InputType.TYPE_MASK_CLASS | InputType.TYPE_MASK_VARIATION);
        return is == (InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_VARIATION_PASSWORD)
                || is == (InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_VARIATION_WEB_PASSWORD)
                || is == (InputType.TYPE_CLASS_NUMBER | InputType.TYPE_NUMBER_VARIATION_PASSWORD);
    }

    private static void put(JSONObject one, String name, CharSequence text) throws JSONException {
        if (text != null && text.length() > 0) {
            one.put(name, text(text));
        }
    }

    private static String text(CharSequence said) {
        return said == null ? "" : said.subSequence(0, Math.min(said.length(), LONGEST)).toString();
    }
}
