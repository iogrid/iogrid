package org.iogrid.phone;

import android.annotation.SuppressLint;
import android.app.UiAutomation;
import android.graphics.Rect;
import android.os.Looper;
import android.text.InputType;
import android.view.accessibility.AccessibilityNodeInfo;

import org.json.JSONArray;
import org.json.JSONException;
import org.json.JSONObject;

import java.util.concurrent.TimeoutException;

/**
 * Reads the texts on the glass, for a program that uses the phone of its owner (docs/contracts/demo-v1, "What is on the glass now"). An app
 * tells them to Android for people who hear their phone, and the shell may ask as they do: "uiautomator dump" does the same, and starts a
 * program for each look. The names were read in the sources of Android 14 (UiAutomationShellWrapper.java, UiAutomation.java).
 *
 * <p>Nothing of this happens before somebody asks: an app can see that its texts are read. What a password field holds is left out here, so it
 * never gets out of the phone as a text.
 */
final class Reader {
    private static final int MOST = 1500; // things on one glass
    private static final int LONGEST = 1000; // characters of one of them
    private static final int DEEPEST = 120;

    private UiAutomation automation;

    /** The window that has the glass: {"w": 720, "h": 1280, "all": [...]}, each thing behind the one that it is in. */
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
        JSONArray all = new JSONArray();
        boolean whole = add(all, root, -1, 0, new Rect(0, 0, size[0], size[1]));
        return new JSONObject().put("w", size[0]).put("h", size[1]).put("cut", !whole).put("all", all).toString();
    }

    @SuppressLint({"PrivateApi", "BlockedPrivateApi"})
    private static UiAutomation connect() throws Exception {
        Class<?> way = Class.forName("android.app.IUiAutomationConnection");
        Object connection = Class.forName("android.app.UiAutomationConnection").getConstructor().newInstance();
        UiAutomation made = UiAutomation.class.getConstructor(Looper.class, way).newInstance(Looper.myLooper(), connection);
        // What its owner has switched on for himself, to hear his phone for example, goes on.
        UiAutomation.class.getMethod("connect", int.class).invoke(made, UiAutomation.FLAG_DONT_SUPPRESS_ACCESSIBILITY_SERVICES);
        try {
            made.waitForIdle(300, 1500); // an app begins to tell its texts only now
        } catch (TimeoutException moves) {
            // Something moves all the time. It is read as it is.
        }
        return made;
    }

    /** false: there was more. */
    @SuppressWarnings("deprecation") // isChecked: Android 14 has nothing else
    private static boolean add(JSONArray all, AccessibilityNodeInfo node, int in, int deep, Rect glass) throws JSONException {
        if (all.length() >= MOST || deep > DEEPEST) {
            return false;
        }
        Rect box = new Rect();
        node.getBoundsInScreen(box);
        if (!node.isVisibleToUser() || !box.intersect(glass)) {
            return true;
        }
        boolean secret = node.isPassword() || forPassword(node.getInputType());
        StringBuilder is = new StringBuilder();
        is.append(node.isClickable() || node.isLongClickable() ? "p" : "").append(node.isEditable() ? "e" : "").append(node.isCheckable() ? "c" : "");
        is.append(node.isChecked() ? "o" : "").append(node.isFocused() ? "f" : "").append(secret ? "s" : "").append(node.isEnabled() ? "" : "d");
        JSONObject one = new JSONObject().put("p", in).put("c", text(node.getClassName())).put("i", is.toString());
        one.put("b", new JSONArray().put(box.left).put(box.top).put(box.right).put(box.bottom));
        put(one, "t", secret || node.isShowingHintText() ? null : node.getText());
        put(one, "d", secret ? null : node.getContentDescription());
        put(one, "h", node.getHintText());
        put(one, "n", node.getViewIdResourceName());
        int here = all.length();
        all.put(one);
        boolean whole = true;
        for (int i = 0; i < node.getChildCount() && whole; i++) {
            AccessibilityNodeInfo child = node.getChild(i);
            whole = child == null || add(all, child, here, deep + 1, glass);
        }
        return whole;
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
