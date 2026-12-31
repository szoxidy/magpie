//go:build windows

package wintoast

import (
	"errors"
	"runtime"
	"strings"
	"testing"

	"github.com/go-ole/go-ole"
)

// An incompatible apartment must stop every push before a factory is
// asked for. A process-wide initialized flag let the second push through.
func TestToastApartmentMismatch(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := ole.CoInitializeEx(0, ole.COINIT_APARTMENTTHREADED); err != nil {
		t.Fatal(err)
	}
	defer ole.CoUninitialize()
	for i := 0; i < 2; i++ {
		err := Push("magpie-test", "<broken")
		var hr *ole.OleError
		if !errors.As(err, &hr) || uint32(hr.Code()) != 0x80010106 { // RPC_E_CHANGED_MODE
			t.Fatalf("push %d on STA: %v", i, err)
		}
	}
}

// Invalid XML stops before Show. Each push on an existing MTA must take
// S_FALSE as success and give back only its own initialization.
func TestToastBalancesWinRT(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := ole.RoInitialize(1); err != nil {
		t.Fatal(err)
	}
	func() {
		defer modcombase.NewProc("RoUninitialize").Call()
		for i := 0; i < 2; i++ {
			if err := Push("magpie-test", "<broken"); err == nil || !strings.Contains(err.Error(), "LoadXml") {
				t.Fatalf("push %d on MTA: %v", i, err)
			}
		}
	}()
	if err := ole.CoInitializeEx(0, ole.COINIT_APARTMENTTHREADED); err != nil {
		t.Fatalf("push left its MTA initialized: %v", err)
	}
	ole.CoUninitialize()
}
