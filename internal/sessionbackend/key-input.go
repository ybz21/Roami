package sessionbackend

// KeyBytes encodes the named keys used by the terminal input endpoints.
func KeyBytes(key string) ([]byte, bool) {
	switch key {
	case "Enter", "C-m":
		return []byte("\r"), true
	case "Escape":
		return []byte("\x1b"), true
	case "Tab":
		return []byte("\t"), true
	case "BTab":
		return []byte("\x1b[Z"), true
	case "BSpace":
		return []byte{0x7f}, true
	case "Space":
		return []byte(" "), true
	case "Up":
		return []byte("\x1b[A"), true
	case "Down":
		return []byte("\x1b[B"), true
	case "Right":
		return []byte("\x1b[C"), true
	case "Left":
		return []byte("\x1b[D"), true
	case "C-c":
		return []byte{0x03}, true
	case "C-d":
		return []byte{0x04}, true
	case "C-u":
		return []byte{0x15}, true
	default:
		if len(key) == 1 {
			return []byte(key), true
		}
		return nil, false
	}
}
