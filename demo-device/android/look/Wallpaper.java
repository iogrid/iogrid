import java.awt.image.BufferedImage;
import java.io.File;
import java.io.IOException;
import javax.imageio.IIOImage;
import javax.imageio.ImageIO;
import javax.imageio.ImageWriteParam;
import javax.imageio.ImageWriter;
import javax.imageio.stream.ImageOutputStream;

/**
 * Draws the wallpaper of the phone: java Wallpaper.java <file.jpg> <width> <height>. A morning over hills, in the colours of ioGrid. It is dark
 * where the names of apps stand in white, and Android takes the colours of its switches and buttons from it. Android makes it as large as the
 * screen needs and shows the left part of it, so another form costs nothing but an edge.
 */
public final class Wallpaper {
    /** The sky from the top to the horizon: where, and its colour. */
    private static final double[] AT = {0.00, 0.30, 0.52, 0.66, 0.76, 0.84};
    private static final int[] SKY = {0x0A2630, 0x0F3B47, 0x1D5F68, 0x4B8A88, 0xB79F7C, 0xF2B66D};

    /** The hills from the back to the front: height, swing, waves over the width, where these begin, the colour of the ridge and of the foot. */
    private static final double[][] HILLS = {
        {0.735, 0.022, 0.80, 0.10, 0x3F7F80, 0x2C666B},
        {0.785, 0.030, 0.62, 0.55, 0x246066, 0x184A52},
        {0.845, 0.034, 0.70, 0.02, 0x134049, 0x0D323B},
        {0.915, 0.030, 0.55, 0.48, 0x0B2A33, 0x071E26},
    };

    private Wallpaper() {}

    public static void main(String[] args) throws IOException {
        int width = Integer.parseInt(args[1]);
        int height = Integer.parseInt(args[2]);
        BufferedImage image = new BufferedImage(width, height, BufferedImage.TYPE_INT_RGB);
        for (int y = 0; y < height; y++) {
            for (int x = 0; x < width; x++) {
                image.setRGB(x, y, at((x + 0.5) / width, (y + 0.5) / height, x, y, height));
            }
        }
        ImageWriter writer = ImageIO.getImageWritersByFormatName("jpeg").next();
        ImageWriteParam how = writer.getDefaultWriteParam();
        how.setCompressionMode(ImageWriteParam.MODE_EXPLICIT);
        how.setCompressionQuality(0.93f);
        try (ImageOutputStream out = ImageIO.createImageOutputStream(new File(args[0]))) {
            writer.setOutput(out);
            writer.write(null, new IIOImage(image, null, null), how);
        } finally {
            writer.dispose();
        }
    }

    private static int at(double x, double y, int column, int row, int height) {
        // The light comes from the right, low over the hills.
        double far = Math.hypot((x - 0.74) * 0.80, (y - 0.745) * 1.55);
        double[] colour = sky(y + 0.05 * (x - 0.5) * (1 - y));
        mix(colour, 0xFFD9A0, 0.62 * Math.exp(-far * far / 0.016));
        mix(colour, 0xF7C07E, 0.34 * Math.exp(-far * far / 0.090));
        for (double[] hill : HILLS) {
            double ridge = hill[0] + hill[1] * Math.sin(2 * Math.PI * (hill[2] * x + hill[3]))
                + 0.35 * hill[1] * Math.sin(2 * Math.PI * (2.1 * hill[2] * x + 3 * hill[3]));
            double below = y - ridge;
            double covers = smooth(below * height + 0.5);
            if (covers <= 0) {
                continue;
            }
            double[] ground = rgb((int) hill[4]);
            mix(ground, (int) hill[5], smooth(below / 0.10));
            mix(ground, 0xF7C07E, 0.26 * Math.exp(-below / 0.018) * Math.exp(-(x - 0.74) * (x - 0.74) / 0.10)); // light on the ridge
            for (int i = 0; i < 3; i++) {
                colour[i] += (ground[i] - colour[i]) * covers;
            }
        }
        // A little noise, or the calm places show steps. It is the same in each picture.
        double noise = (((column * 73856093) ^ (row * 19349663)) >>> 8 & 0xFF) / 255.0 - 0.5;
        int is = 0;
        for (int i = 0; i < 3; i++) {
            is = is << 8 | (int) Math.max(0, Math.min(255, Math.round(colour[i] + 1.4 * noise)));
        }
        return is;
    }

    private static double[] sky(double y) {
        int i = 0;
        while (i < AT.length - 2 && y > AT[i + 1]) {
            i++;
        }
        double[] colour = rgb(SKY[i]);
        mix(colour, SKY[i + 1], smooth((y - AT[i]) / (AT[i + 1] - AT[i])) * 0.5 + 0.5 * Math.max(0, Math.min(1, (y - AT[i]) / (AT[i + 1] - AT[i]))));
        return colour;
    }

    private static double smooth(double t) {
        double in = Math.max(0, Math.min(1, t));
        return in * in * (3 - 2 * in);
    }

    private static double[] rgb(int colour) {
        return new double[] {colour >> 16 & 0xFF, colour >> 8 & 0xFF, colour & 0xFF};
    }

    private static void mix(double[] colour, int with, double part) {
        double[] other = rgb(with);
        for (int i = 0; i < 3; i++) {
            colour[i] += (other[i] - colour[i]) * part;
        }
    }
}
