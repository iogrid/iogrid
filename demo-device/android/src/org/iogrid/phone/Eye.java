package org.iogrid.phone;

import android.app.ActivityManager;
import android.graphics.PixelFormat;
import android.media.Image;
import android.media.ImageReader;
import android.os.Handler;
import android.os.HandlerThread;
import android.os.Looper;

import java.io.BufferedReader;
import java.io.FileDescriptor;
import java.io.FileOutputStream;
import java.io.InputStreamReader;
import java.io.PrintStream;
import java.io.RandomAccessFile;
import java.nio.ByteBuffer;
import java.nio.MappedByteBuffer;
import java.nio.channels.FileChannel;
import java.nio.charset.StandardCharsets;
import java.util.Arrays;
import java.util.List;

/**
 * The eye and the hand of the program outside (internal/android). It runs as the user "shell", who may look at the glass
 * and touch it:
 *
 * <pre>CLASSPATH=/iogrid/phone.apk app_process / org.iogrid.phone.Eye /iogrid/glass</pre>
 *
 * The pictures go into that file, which both sides have in their memory, as the pixels are: this Android has no encoder for
 * video, and a pipe would copy 100 MB a second several times. One picture is in it at a time.
 *
 * Standard output, one line each:
 *   ready                               it can see and touch
 *   picture <width> <height> <stride>   a new one is in the file (RGBA, stride in bytes)
 *   front <package>/<activity>          who has the glass now
 *   alive 1 | alive 0                   the app of "app" runs, or not
 *   texts <number> <JSON>               the answer to "texts" (Reader), or nothing behind the number when there is none
 *   fault <words>                       something did not work
 * Standard input:
 *   next                                the picture was read, there may be another one
 *   app <package>
 *   touch down|move|up <finger> <x> <y>  parts of the picture, 0 to 1
 *   key <code of Android> [the keys that are held with it, as Android counts them]
 *   text <UTF-8, hexadecimal>
 *   texts <number>                      which texts are on the glass?
 * It ends with its input.
 */
public final class Eye {
    private static final long LOOKS_EVERY = 150; // ms
    private static final String INTERFACE = "com.android.systemui"; // the bars, and how one app goes over into another

    private final PrintStream out = new PrintStream(new FileOutputStream(FileDescriptor.out), false);
    private final MappedByteBuffer file;
    private final Handler painter;
    private final Hand hand = new Hand();
    private Handler reader; // has a thread of its own: an app may take long to say its texts, and no finger waits for that
    private final Reader texts = new Reader(); // only that thread has it

    // Only the painter has these.
    private ImageReader images;
    private AutoCloseable mirror;
    private int width;
    private int height;
    private int with; // the process of the interface that was there when the mirror was opened
    private boolean waits; // a picture that has no room yet
    private boolean room = true;

    private volatile String app = "";
    private String front = "";
    private int alive = -1;

    private Eye(String path) throws Exception {
        try (RandomAccessFile f = new RandomAccessFile(path, "rw"); FileChannel channel = f.getChannel()) {
            file = channel.map(FileChannel.MapMode.READ_WRITE, 0, channel.size());
        }
        HandlerThread thread = new HandlerThread("painter");
        thread.start();
        painter = new Handler(thread.getLooper());
    }

    // Only the system itself should call prepareMainLooper; here no system has done it.
    @SuppressWarnings("deprecation")
    public static void main(String[] args) {
        int code = 0;
        try {
            Looper.prepareMainLooper();
            new Eye(args[0]).run();
        } catch (Throwable e) {
            System.out.println("fault " + words(e));
            code = 1;
        }
        System.out.flush();
        System.exit(code); // threads of the system would keep the process
    }

    private void run() throws Exception {
        painter.post(this::look);
        BufferedReader in = new BufferedReader(new InputStreamReader(System.in, StandardCharsets.UTF_8));
        for (String line = in.readLine(); line != null; line = in.readLine()) {
            try {
                does(line.split(" "));
            } catch (Throwable e) {
                // Never what was typed or where: only which kind of order it was.
                say("fault " + line.split(" ")[0] + ": " + words(e));
            }
        }
    }

    private void does(String[] order) throws Exception {
        switch (order[0]) {
            case "next":
                painter.post(() -> {
                    room = true;
                    paint();
                });
                break;
            case "app":
                app = order[1];
                break;
            case "touch":
                int[] size = Phone.size();
                hand.touch(order[1], Integer.parseInt(order[2]), Float.parseFloat(order[3]) * size[0], Float.parseFloat(order[4]) * size[1]);
                break;
            case "key":
                hand.key(Integer.parseInt(order[1]), order.length > 2 ? Integer.parseInt(order[2]) : 0);
                break;
            case "text":
                hand.text(text(order[1]));
                break;
            case "texts":
                if (reader == null) {
                    HandlerThread thread = new HandlerThread("reader");
                    thread.start();
                    reader = new Handler(thread.getLooper());
                }
                reader.post(() -> read(order[1]));
                break;
            default:
                say("fault an order that is none");
        }
    }

    private void read(String number) {
        String all = "";
        try {
            all = texts.read();
        } catch (Throwable e) {
            say("fault the texts: " + words(e));
        }
        say("texts " + number + " " + all);
    }

    private static String text(String digits) {
        byte[] raw = new byte[digits.length() / 2];
        for (int i = 0; i < raw.length; i++) {
            raw[i] = (byte) Integer.parseInt(digits.substring(2 * i, 2 * i + 2), 16);
        }
        return new String(raw, StandardCharsets.UTF_8);
    }

    /** Looks at the phone again and again: its size, who is in front, whether the app runs. */
    private void look() {
        painter.postDelayed(this::look, LOOKS_EVERY);
        List<ActivityManager.RunningAppProcessInfo> running;
        try {
            running = Phone.running();
        } catch (Throwable e) {
            say("fault what runs: " + words(e));
            return;
        }
        try {
            int[] size = Phone.size();
            int there = running.stream().filter(p -> p.processName.equals(INTERFACE)).mapToInt(p -> p.pid).findFirst().orElse(with);
            // When the interface ends, Android goes on with a new one, but not with a mirror of before: no picture comes any more.
            if (size[0] != width || size[1] != height || there != with) {
                with = there; // when it does not work it is said once, not each time
                open(size[0], size[1]);
            }
        } catch (Throwable e) {
            say("fault the picture: " + words(e));
        }
        try {
            String now = Phone.front();
            if (!now.equals(front)) {
                front = now;
                say("front " + now);
            }
            String name = app;
            int runs = name.isEmpty() ? -1 : running.stream().anyMatch(p -> Arrays.asList(p.pkgList).contains(name)) ? 1 : 0;
            if (runs != alive) {
                alive = runs;
                if (runs >= 0) {
                    say("alive " + runs);
                }
            }
        } catch (Throwable e) {
            say("fault who is in front: " + words(e));
        }
    }

    /** Begins to look at a glass of this size: at the start, and when the phone has turned. */
    private void open(int wide, int high) throws Exception {
        boolean first = width == 0;
        width = wide;
        height = high;
        if (mirror != null) {
            mirror.close();
            images.close();
        }
        images = ImageReader.newInstance(wide, high, PixelFormat.RGBA_8888, 3);
        images.setOnImageAvailableListener(r -> {
            waits = true;
            paint();
        }, painter);
        mirror = Phone.mirror(wide, high, images.getSurface());
        if (first) {
            say("ready");
        }
    }

    /** Puts the newest picture into the file, when there is one and the last one was read. */
    private void paint() {
        if (!room || !waits) {
            return;
        }
        waits = false;
        try (Image image = images.acquireLatestImage()) {
            if (image == null) {
                return;
            }
            Image.Plane plane = image.getPlanes()[0];
            ByteBuffer pixels = plane.getBuffer();
            if (pixels.remaining() > file.capacity()) {
                throw new IllegalStateException("a picture of " + pixels.remaining() + " bytes");
            }
            file.clear();
            file.put(pixels);
            room = false;
            say("picture " + image.getWidth() + " " + image.getHeight() + " " + plane.getRowStride());
        } catch (Throwable e) {
            say("fault a picture: " + words(e));
        }
    }

    private void say(String line) {
        synchronized (out) {
            out.print(line + "\n");
            out.flush();
        }
    }

    private static String words(Throwable e) {
        Throwable cause = e;
        while (cause.getCause() != null) {
            cause = cause.getCause();
        }
        return cause.toString().replace('\n', ' ');
    }
}
