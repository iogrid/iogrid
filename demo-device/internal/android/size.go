package android

// sizes are the forms behind the words of an order (docs/contracts/demo-v1/sizes.json). What an app sees of a size is how many points it is
// wide and high: 360 by 640, 411 by 914, 448 by 996 and 800 by 1280. The pixels are as few as look sharp in a window on a screen, because this
// machine draws and packs each of them itself.
var sizes = map[string]Form{
	"small":  Usual,
	"normal": {Width: 720, Height: 1600, DPI: 280, FPS: 30},
	"large":  {Width: 784, Height: 1744, DPI: 280, FPS: 30},
	"tablet": {Width: 1000, Height: 1600, DPI: 200, FPS: 30},
}

// Sized is the form for the word of an order. Without a word it is Usual, as for an order from before there were sizes, and so it is for a word
// that this program does not know: the phone says its form itself, and the page tells its owner that it is another one than they have chosen.
func Sized(word string) Form {
	if f, known := sizes[word]; known {
		return f
	}
	return Usual
}
