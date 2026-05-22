//go:build windows

package main

import (
	"fmt"
	"strings"
	"syscall"
	"unicode/utf16"
	"unsafe"
)

const (
	inputKeyboard    = 1
	keyeventfKeyUp   = 0x0002
	keyeventfUnicode = 0x0004
)

var (
	user32        = syscall.NewLazyDLL("user32.dll")
	procSendInput = user32.NewProc("SendInput")
)

var virtualKeys = map[string]uint16{
	"backspace":  0x08,
	"tab":        0x09,
	"enter":      0x0D,
	"return":     0x0D,
	"shift":      0x10,
	"ctrl":       0x11,
	"control":    0x11,
	"alt":        0x12,
	"pause":      0x13,
	"capslock":   0x14,
	"esc":        0x1B,
	"escape":     0x1B,
	"space":      0x20,
	"pageup":     0x21,
	"pagedown":   0x22,
	"end":        0x23,
	"home":       0x24,
	"left":       0x25,
	"up":         0x26,
	"right":      0x27,
	"down":       0x28,
	"insert":     0x2D,
	"delete":     0x2E,
	"del":        0x2E,
	"meta":       0x5B,
	"win":        0x5B,
	"windows":    0x5B,
	"numlock":    0x90,
	"scrolllock": 0x91,
}

type keyboardInput struct {
	Vk        uint16
	Scan      uint16
	Flags     uint32
	Time      uint32
	ExtraInfo uintptr
}

type input struct {
	Type uint32
	Ki   keyboardInput
	Pad  uintptr
}

func typeText(text string) error {
	if text == "" {
		return nil
	}

	units := utf16.Encode([]rune(text))
	events := make([]input, 0, len(units)*2)
	for _, unit := range units {
		events = append(events, input{
			Type: inputKeyboard,
			Ki: keyboardInput{
				Scan:  unit,
				Flags: keyeventfUnicode,
			},
		})
		events = append(events, input{
			Type: inputKeyboard,
			Ki: keyboardInput{
				Scan:  unit,
				Flags: keyeventfUnicode | keyeventfKeyUp,
			},
		})
	}

	return sendInputs(events)
}

func pressKeys(keys []string) error {
	if len(keys) == 0 {
		return nil
	}

	vks := make([]uint16, 0, len(keys))
	for _, key := range keys {
		vk, err := virtualKey(key)
		if err != nil {
			return err
		}
		vks = append(vks, vk)
	}

	events := make([]input, 0, len(vks)*2)
	if len(vks) == 1 {
		events = append(events, keyDown(vks[0]), keyUp(vks[0]))
		return sendInputs(events)
	}

	for _, vk := range vks[:len(vks)-1] {
		events = append(events, keyDown(vk))
	}
	last := vks[len(vks)-1]
	events = append(events, keyDown(last), keyUp(last))
	for i := len(vks) - 2; i >= 0; i-- {
		events = append(events, keyUp(vks[i]))
	}

	return sendInputs(events)
}

func keyDown(vk uint16) input {
	return input{
		Type: inputKeyboard,
		Ki: keyboardInput{
			Vk: vk,
		},
	}
}

func keyUp(vk uint16) input {
	return input{
		Type: inputKeyboard,
		Ki: keyboardInput{
			Vk:    vk,
			Flags: keyeventfKeyUp,
		},
	}
}

func virtualKey(key string) (uint16, error) {
	normalized := strings.ToLower(strings.TrimSpace(key))
	normalized = strings.ReplaceAll(normalized, "_", "")
	normalized = strings.ReplaceAll(normalized, "-", "")
	normalized = strings.ReplaceAll(normalized, " ", "")
	if vk, ok := virtualKeys[normalized]; ok {
		return vk, nil
	}

	if len(normalized) == 1 {
		ch := normalized[0]
		if ch >= 'a' && ch <= 'z' {
			return uint16(ch - 'a' + 'A'), nil
		}
		if ch >= '0' && ch <= '9' {
			return uint16(ch), nil
		}
	}

	if strings.HasPrefix(normalized, "f") {
		n := strings.TrimPrefix(normalized, "f")
		switch n {
		case "1":
			return 0x70, nil
		case "2":
			return 0x71, nil
		case "3":
			return 0x72, nil
		case "4":
			return 0x73, nil
		case "5":
			return 0x74, nil
		case "6":
			return 0x75, nil
		case "7":
			return 0x76, nil
		case "8":
			return 0x77, nil
		case "9":
			return 0x78, nil
		case "10":
			return 0x79, nil
		case "11":
			return 0x7A, nil
		case "12":
			return 0x7B, nil
		}
	}

	return 0, fmt.Errorf("unsupported key %q", key)
}

func sendInputs(events []input) error {
	if len(events) == 0 {
		return nil
	}

	sent, _, callErr := procSendInput.Call(
		uintptr(len(events)),
		uintptr(unsafe.Pointer(&events[0])),
		unsafe.Sizeof(events[0]),
	)
	if sent != uintptr(len(events)) {
		if callErr != syscall.Errno(0) {
			return fmt.Errorf("SendInput sent %d/%d events: %w", sent, len(events), callErr)
		}
		return fmt.Errorf("SendInput sent %d/%d events", sent, len(events))
	}
	return nil
}
