package org.iogrid.phone;

import android.app.Activity;
import android.graphics.Color;
import android.os.Bundle;
import android.view.Gravity;
import android.widget.TextView;

/**
 * Stands in the place of every other program of the phone: the browser, the settings, the telephone. A visitor who
 * leaves his app by a link reads here why he does not get there, and is back in his app after three seconds.
 */
public final class Sign extends Activity {
    private static final int TO_READ = 3000;
    static final int BACKGROUND = Color.rgb(17, 24, 39);

    @Override
    protected void onCreate(Bundle state) {
        super.onCreate(state);
        TextView words = new TextView(this);
        words.setText("This leads out of the app.\n\nIn a demo you can use only the app itself. "
                + "You will be back in it in a moment.");
        words.setTextSize(20);
        words.setTextColor(Color.WHITE);
        words.setBackgroundColor(BACKGROUND);
        words.setGravity(Gravity.CENTER);
        int edge = Math.round(32 * getResources().getDisplayMetrics().density);
        words.setPadding(edge, edge, edge, edge);
        setContentView(words);
        // When this one is gone Android shows what was there before: the app.
        words.postDelayed(this::finish, TO_READ);
    }
}
