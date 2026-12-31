//go:build windows

package notifications

import (
	"errors"
	"syscall"
	"testing"
	"unsafe"

	"git.sr.ht/~jackmordaunt/go-toast/v2/internal/winrt/data/xml/dom"
	"github.com/go-ole/go-ole"
)

// Exercise the COM calling convention without showing a notification.
func TestToastFactoryReceivers(t *testing.T) {
	var manager iToastNotificationManagerStatics5
	var mt iToastNotificationManagerStatics5Vtbl
	manager.RawVTable = (*interface{})(unsafe.Pointer(&mt))
	var factory iToastNotificationFactory
	var ft iToastNotificationFactoryVtbl
	factory.RawVTable = (*interface{})(unsafe.Pointer(&ft))
	var released []unsafe.Pointer
	mt.Release = syscall.NewCallback(func(this unsafe.Pointer) uintptr {
		released = append(released, this)
		return 0
	})
	ft.Release = mt.Release
	var gotManager *iToastNotificationManagerStatics5
	mt.GetDefault = syscall.NewCallback(func(this *iToastNotificationManagerStatics5, out **ToastNotificationManagerForUser) uintptr {
		gotManager = this
		return ole.S_OK // a stub that left out the result
	})
	var gotFactory *iToastNotificationFactory
	var gotDoc *dom.XmlDocument
	ft.CreateToastNotification = syscall.NewCallback(func(this *iToastNotificationFactory, doc *dom.XmlDocument, out **ToastNotification) uintptr {
		gotFactory, gotDoc = this, doc
		return ole.E_NOINTERFACE
	})
	var hr *ole.OleError
	if _, err := manager.getDefault(); !errors.As(err, &hr) || hr.Code() != ole.E_POINTER || gotManager != &manager {
		t.Errorf("GetDefault: this %p, want %p, error %v", gotManager, &manager, err)
	}
	doc := new(dom.XmlDocument)
	if _, err := factory.create(doc); !errors.As(err, &hr) || hr.Code() != ole.E_NOINTERFACE || gotFactory != &factory || gotDoc != doc {
		t.Errorf("CreateToastNotification: this %p, doc %p, error %v", gotFactory, gotDoc, err)
	}
	if len(released) != 2 || released[0] != unsafe.Pointer(&manager) || released[1] != unsafe.Pointer(&factory) {
		t.Errorf("released %v", released)
	}
	if _, err := (*iToastNotificationManagerStatics5)(nil).getDefault(); err == nil {
		t.Error("accepted a missing manager factory")
	}
	if _, err := (*iToastNotificationFactory)(nil).create(doc); err == nil {
		t.Error("accepted a missing toast factory")
	}
}
