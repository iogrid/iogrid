package org.iogrid.keeper;

import android.Manifest;
import android.app.Activity;
import android.app.role.RoleManager;
import android.content.BroadcastReceiver;
import android.content.Context;
import android.content.Intent;
import android.content.IntentFilter;
import android.content.SharedPreferences;
import android.content.pm.PackageManager;
import android.database.Cursor;
import android.database.sqlite.SQLiteDatabase;
import android.graphics.Canvas;
import android.graphics.Color;
import android.graphics.Paint;
import android.os.Bundle;
import android.os.Environment;
import android.os.PowerManager;
import android.provider.Settings;
import android.security.keystore.KeyGenParameterSpec;
import android.security.keystore.KeyProperties;
import android.util.Base64;
import android.util.Log;
import android.view.MotionEvent;
import android.view.View;

import java.io.File;
import java.io.FileOutputStream;
import java.io.RandomAccessFile;
import java.nio.charset.StandardCharsets;
import java.security.KeyStore;
import java.util.TimeZone;
import java.util.UUID;
import javax.crypto.Cipher;
import javax.crypto.KeyGenerator;
import javax.crypto.SecretKey;
import javax.crypto.spec.GCMParameterSpec;

/**
 * Keeps things the ways most apps do, and says at each start what it finds again: a sign-in whose key lies in Android's keystore, a
 * database that is written at each touch, a note that nobody waits for, one that is written when the app leaves the glass, and a file in
 * the shared storage. It says also what its user allows it. Its picture never stands still, so that a phone that does is seen.
 */
public final class Main extends Activity {
    private static final String KEY = "keeper";
    private static final String TEXT = "a sign-in that has to stay";

    private SQLiteDatabase touches;
    private SharedPreferences notes;

    @Override
    protected void onCreate(Bundle saved) {
        super.onCreate(saved);
        String sign;
        try {
            sign = signIn();
        } catch (Exception e) {
            sign = "LOST:" + e.getClass().getSimpleName();
        }
        notes = getSharedPreferences("notes", MODE_PRIVATE);
        touches = openOrCreateDatabase("touches", Context.MODE_PRIVATE | Context.MODE_ENABLE_WRITE_AHEAD_LOGGING, null);
        String whole = one("PRAGMA integrity_check");
        touches.execSQL("CREATE TABLE IF NOT EXISTS touches (at INTEGER, what TEXT)");
        long version = getSystemService(android.app.ActivityManager.class) == null ? 0 : version();
        say("found sign-in=" + sign + " database=" + whole + " touches=" + one("SELECT count(*) FROM touches")
                + " note=" + notes.getInt("note", 0) + " left=" + notes.getInt("left", 0) + " shared=" + shared()
                + " version=" + version + " phone=" + Settings.Secure.getString(getContentResolver(), Settings.Secure.ANDROID_ID) + may());
        say("zone " + TimeZone.getDefault().getID());
        registerReceiver(new BroadcastReceiver() {
            @Override
            public void onReceive(Context context, Intent intent) {
                say("zone " + TimeZone.getDefault().getID());
            }
        }, new IntentFilter(Intent.ACTION_TIMEZONE_CHANGED));
        setContentView(new Moving(this));
        if (getIntent().hasExtra("asks")) {
            requestPermissions(new String[] {Manifest.permission.CAMERA, Manifest.permission.POST_NOTIFICATIONS,
                    Manifest.permission.ACCESS_FINE_LOCATION, Manifest.permission.ACCESS_COARSE_LOCATION}, 1);
        }
    }

    /** What its user allows it, and has chosen it for. */
    private String may() {
        String keys = Settings.Secure.getString(getContentResolver(), Settings.Secure.DEFAULT_INPUT_METHOD);
        return is("files", Environment.isExternalStorageManager())
                + is("installs", getPackageManager().canRequestPackageInstalls())
                + is("over", Settings.canDrawOverlays(this))
                + is("camera", has(Manifest.permission.CAMERA))
                + is("notices", has(Manifest.permission.POST_NOTIFICATIONS))
                + is("place", has(Manifest.permission.ACCESS_FINE_LOCATION))
                + is("browser", getSystemService(RoleManager.class).isRoleHeld(RoleManager.ROLE_BROWSER))
                + is("keys", keys != null && keys.startsWith(getPackageName() + "/"))
                + is("battery", getSystemService(PowerManager.class).isIgnoringBatteryOptimizations(getPackageName()));
    }

    private static String is(String what, boolean yes) {
        return " " + what + "=" + (yes ? "yes" : "no");
    }

    private boolean has(String permission) {
        return checkSelfPermission(permission) == PackageManager.PERMISSION_GRANTED;
    }

    private long version() {
        try {
            return getPackageManager().getPackageInfo(getPackageName(), 0).getLongVersionCode();
        } catch (PackageManager.NameNotFoundException e) {
            return -1;
        }
    }

    private static void say(String what) {
        Log.i("KEEPER", what);
    }

    private String one(String question) {
        try (Cursor c = touches.rawQuery(question, null)) {
            return c.moveToFirst() ? c.getString(0) : "none";
        }
    }

    @Override
    public boolean dispatchTouchEvent(MotionEvent e) {
        if (e.getActionMasked() == MotionEvent.ACTION_DOWN) {
            touches.execSQL("INSERT INTO touches VALUES (?, ?)", new Object[] {e.getEventTime(), UUID.randomUUID().toString()});
            int n = Integer.parseInt(one("SELECT count(*) FROM touches"));
            notes.edit().putInt("note", n).apply(); // as most apps do it: nobody waits for the disk
            say("touch " + n);
        }
        return super.dispatchTouchEvent(e);
    }

    @Override
    protected void onStop() {
        super.onStop();
        int n = Integer.parseInt(one("SELECT count(*) FROM touches"));
        notes.edit().putInt("left", n).apply();
        say("left " + n);
    }

    private String shared() {
        File file = new File(getExternalFilesDir(null), "shared.txt");
        try {
            if (!file.exists()) {
                try (FileOutputStream to = new FileOutputStream(file)) {
                    to.write(TEXT.getBytes(StandardCharsets.UTF_8));
                }
                return "NEW";
            }
            byte[] all = new byte[TEXT.length()];
            try (RandomAccessFile from = new RandomAccessFile(file, "r")) {
                from.readFully(all);
            }
            return TEXT.equals(new String(all, StandardCharsets.UTF_8)) ? "SAME" : "LOST";
        } catch (java.io.IOException e) {
            return "LOST:" + e.getClass().getSimpleName();
        }
    }

    private String signIn() throws Exception {
        SharedPreferences files = getSharedPreferences("kept", MODE_PRIVATE);
        KeyStore store = KeyStore.getInstance("AndroidKeyStore");
        store.load(null);
        String kept = files.getString("text", null);
        if (kept == null) {
            KeyGenerator maker = KeyGenerator.getInstance(KeyProperties.KEY_ALGORITHM_AES, "AndroidKeyStore");
            maker.init(new KeyGenParameterSpec.Builder(KEY, KeyProperties.PURPOSE_ENCRYPT | KeyProperties.PURPOSE_DECRYPT)
                    .setBlockModes(KeyProperties.BLOCK_MODE_GCM)
                    .setEncryptionPaddings(KeyProperties.ENCRYPTION_PADDING_NONE)
                    .build());
            Cipher cipher = Cipher.getInstance("AES/GCM/NoPadding");
            cipher.init(Cipher.ENCRYPT_MODE, maker.generateKey());
            byte[] body = cipher.doFinal(TEXT.getBytes(StandardCharsets.UTF_8));
            files.edit()
                    .putString("iv", Base64.encodeToString(cipher.getIV(), Base64.NO_WRAP))
                    .putString("text", Base64.encodeToString(body, Base64.NO_WRAP))
                    .commit();
            return "NEW";
        }
        if (!store.containsAlias(KEY)) {
            return "LOST:no-key";
        }
        Cipher cipher = Cipher.getInstance("AES/GCM/NoPadding");
        cipher.init(Cipher.DECRYPT_MODE, (SecretKey) store.getKey(KEY, null),
                new GCMParameterSpec(128, Base64.decode(files.getString("iv", ""), Base64.NO_WRAP)));
        String text = new String(cipher.doFinal(Base64.decode(kept, Base64.NO_WRAP)), StandardCharsets.UTF_8);
        return TEXT.equals(text) ? "SAME" : "LOST:another-text";
    }

    private static final class Moving extends View {
        private final Paint paint = new Paint();
        private int n;

        Moving(Context context) {
            super(context);
            paint.setColor(Color.WHITE);
        }

        @Override
        protected void onDraw(Canvas canvas) {
            canvas.drawColor(Color.rgb(20, 90, 60));
            n = (n + 7) % Math.max(1, getWidth());
            canvas.drawRect(n, 200, n + 80, 280, paint);
            postInvalidateOnAnimation();
        }
    }
}
