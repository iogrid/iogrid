package keep

// For the tests, which are outside.
var (
	Put          = put
	AttributesOf = attributesOf
)

// SaysNothing is a system on which a write into memory changes no time of the file.
func SaysNothing(yes bool) { tells = !yes }
