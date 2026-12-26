package org.iogrid.probe;

import android.Manifest;
import android.app.Activity;
import android.content.ActivityNotFoundException;
import android.content.Context;
import android.content.Intent;
import android.content.pm.ActivityInfo;
import android.graphics.Canvas;
import android.graphics.Color;
import android.graphics.Paint;
import android.net.Uri;
import android.os.Bundle;
import android.provider.Settings;
import android.text.Editable;
import android.text.TextWatcher;
import android.util.Log;
import android.view.KeyEvent;
import android.view.MotionEvent;
import android.view.View;
import android.webkit.WebView;
import android.webkit.WebViewClient;
import android.widget.EditText;
import android.widget.LinearLayout;
import java.io.IOException;
import java.net.InetSocketAddress;
import java.net.Socket;

/** A green board that is white under a finger, and a field for a text. The trial asks for the rest: am start --es way WHAT. */
public final class Main extends Activity {
    private Board board;
    private LinearLayout all;

    /** One line for the trial: when, what, and more about it. */
    static void say(String what) {
        Log.i("PROBE", System.currentTimeMillis() + " " + what);
    }

    @Override
    protected void onCreate(Bundle saved) {
        super.onCreate(saved);
        board = new Board(this);
        EditText field = new EditText(this);
        field.setHint("Write here");
        field.setMinHeight(160);
        field.addTextChangedListener(new TextWatcher() {
            @Override public void beforeTextChanged(CharSequence s, int start, int count, int after) { }
            @Override public void onTextChanged(CharSequence s, int start, int before, int count) { }
            @Override public void afterTextChanged(Editable s) {
                say("text " + s.toString().replace("\n", "<enter>"));
            }
        });
        all = new LinearLayout(this);
        all.setOrientation(LinearLayout.VERTICAL);
        all.setBackgroundColor(Color.LTGRAY);
        all.addView(field, new LinearLayout.LayoutParams(-1, -2));
        all.addView(board, new LinearLayout.LayoutParams(-1, 0, 1));
        setContentView(all);
        field.addOnLayoutChangeListener((v, left, top, right, bottom, a, b, c, d) -> {
            int[] at = new int[2];
            v.getLocationOnScreen(at);
            View whole = getWindow().getDecorView();
            say("field " + (at[0] + v.getWidth() / 2f) / whole.getWidth() + " " + (at[1] + v.getHeight() / 2f) / whole.getHeight());
        });
        say("begins");
        does(getIntent());
    }

    @Override
    protected void onNewIntent(Intent intent) {
        super.onNewIntent(intent);
        does(intent);
    }

    @Override
    protected void onResume() {
        super.onResume();
        say("front");
    }

    @Override
    protected void onPause() {
        super.onPause();
        say("away");
    }

    @Override
    public boolean dispatchKeyEvent(KeyEvent event) {
        if (event.getAction() == KeyEvent.ACTION_DOWN && event.getRepeatCount() == 0) {
            say("key " + event.getKeyCode());
        }
        return super.dispatchKeyEvent(event);
    }

    private void does(Intent intent) {
        if (Intent.ACTION_VIEW.equals(intent.getAction())) {
            say("link " + intent.getDataString());
        }
        String way = intent.getStringExtra("way");
        if (way == null) {
            return;
        }
        try {
            switch (way) {
                case "link":
                    startActivity(new Intent(Intent.ACTION_VIEW, Uri.parse("https://example.org/")));
                    break;
                case "settings":
                    startActivity(new Intent(Settings.ACTION_SETTINGS));
                    break;
                case "dial":
                    startActivity(new Intent(Intent.ACTION_DIAL, Uri.parse("tel:5550100")));
                    break;
                case "store":
                    startActivity(new Intent(Intent.ACTION_VIEW, Uri.parse("market://details?id=org.example")));
                    break;
                case "share":
                    startActivity(Intent.createChooser(new Intent(Intent.ACTION_SEND).setType("text/plain").putExtra(Intent.EXTRA_TEXT, "a text"), "Share"));
                    break;
                case "file":
                    startActivity(new Intent(Intent.ACTION_OPEN_DOCUMENT).addCategory(Intent.CATEGORY_OPENABLE).setType("*/*"));
                    break;
                case "ask":
                    requestPermissions(new String[] {Manifest.permission.POST_NOTIFICATIONS}, 1);
                    break;
                case "home":
                    startActivity(new Intent(Intent.ACTION_MAIN).addCategory(Intent.CATEGORY_HOME));
                    break;
                case "wide":
                    setRequestedOrientation(ActivityInfo.SCREEN_ORIENTATION_LANDSCAPE);
                    break;
                case "upright":
                    setRequestedOrientation(ActivityInfo.SCREEN_ORIENTATION_UNSPECIFIED);
                    break;
                case "moves":
                    board.moves(true);
                    break;
                case "rests":
                    board.moves(false);
                    break;
                case "web":
                    web();
                    break;
                case "net":
                    new Thread(() -> net(intent.getStringExtra("places").split(","))).start();
                    break;
                case "crash":
                    throw new IllegalStateException("as the trial asked");
                default:
                    say("unknown " + way);
                    break;
            }
            say("did " + way);
        } catch (ActivityNotFoundException none) {
            say("nobody " + way);
        }
    }

    private static void net(String[] places) {
        for (String place : places) {
            int end = place.lastIndexOf(':');
            String host = place.substring(0, end).replace("[", "").replace("]", "");
            try (Socket s = new Socket()) {
                s.connect(new InetSocketAddress(host, Integer.parseInt(place.substring(end + 1))), 3000);
                say("open " + place);
            } catch (IOException shut) {
                say("shut " + place);
            }
        }
    }

    private void web() {
        WebView page = new WebView(this);
        page.setWebViewClient(new WebViewClient() {
            @Override public void onPageFinished(WebView view, String url) {
                say("web " + view.getSettings().getUserAgentString());
            }
        });
        page.loadData("<body style='background:#ffd'><h1>A page inside the app</h1>", "text/html", "UTF-8");
        all.addView(page, new LinearLayout.LayoutParams(-1, 300));
    }

    private static final class Board extends View {
        private final Paint paint = new Paint(Paint.ANTI_ALIAS_FLAG);
        private final float[] x = new float[10];
        private final float[] y = new float[10];
        private final boolean[] down = new boolean[10];
        private boolean moving;
        private int frames;
        private long since;

        Board(Context context) {
            super(context);
            paint.setTextSize(40);
        }

        void moves(boolean yes) {
            moving = yes;
            since = 0;
            invalidate();
        }

        @Override
        public boolean onTouchEvent(MotionEvent e) {
            View whole = getRootView();
            int action = e.getActionMasked();
            for (int i = 0; i < e.getPointerCount(); i++) {
                int id = e.getPointerId(i);
                x[id] = e.getX(i);
                y[id] = e.getY(i);
                boolean lifted = action == MotionEvent.ACTION_UP || action == MotionEvent.ACTION_CANCEL || action == MotionEvent.ACTION_POINTER_UP && e.getActionIndex() == i;
                String at = id + " " + e.getRawX(i) / whole.getWidth() + " " + e.getRawY(i) / whole.getHeight();
                if (lifted) {
                    say("up " + at);
                } else if (!down[id]) {
                    say("down " + at);
                } else {
                    say("move " + at);
                }
                down[id] = !lifted;
            }
            invalidate();
            return true;
        }

        @Override
        protected void onDraw(Canvas canvas) {
            boolean any = false;
            for (boolean one : down) {
                any |= one;
            }
            canvas.drawColor(any ? Color.WHITE : Color.rgb(0, 160, 70));
            paint.setColor(Color.rgb(200, 40, 40));
            for (int id = 0; id < down.length; id++) {
                if (down[id]) {
                    canvas.drawCircle(x[id], y[id], 60, paint);
                }
            }
            if (!moving) {
                return;
            }
            // Text that runs and boxes that go across: as when somebody scrolls.
            long now = System.currentTimeMillis();
            paint.setColor(Color.BLACK);
            for (int line = 0; line * 60 < getHeight() + 60; line++) {
                canvas.drawText("line " + (line + now / 100) + " of a long page that goes up and up", 20, line * 60 - now / 2 % 60, paint);
            }
            paint.setColor(Color.BLUE);
            canvas.drawRect(now / 3 % getWidth(), 200, now / 3 % getWidth() + 150, 350, paint);
            frames++;
            if (since == 0) {
                since = now;
                frames = 0;
            } else if (now - since >= 1000) {
                say("draws " + frames);
                since = now;
                frames = 0;
            }
            invalidate();
        }
    }
}
