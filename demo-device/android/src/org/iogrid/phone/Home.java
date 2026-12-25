package org.iogrid.phone;

import android.app.Activity;
import android.os.Bundle;
import android.view.View;

/**
 * The home screen of a phone that has one app: nothing. Android shows it when Back leads out of the app, and when the
 * app has ended. The program outside sees it in front and brings the app back, or says that it has stopped.
 */
public final class Home extends Activity {
    @Override
    protected void onCreate(Bundle state) {
        super.onCreate(state);
        View nothing = new View(this);
        nothing.setBackgroundColor(Sign.BACKGROUND);
        setContentView(nothing);
    }
}
