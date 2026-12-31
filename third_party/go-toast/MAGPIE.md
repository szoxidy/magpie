# go-toast v2.0.3, as magpie builds it

git.sr.ht/~jackmordaunt/go-toast/v2 (Unlicense or MIT, LICENSE here), the
packages Wails' notifications use (`wintoast` and `internal`), without the
upstream tests, examples, `toast.go` and `tmpl`, with these local changes:

- wintoast: `pushPowershell` and `buildPowershell` are gone. When Windows
  refused a toast (one past 5 KB, a thread in another COM mode, notifications
  off), upstream wrote the notification's XML into a PowerShell script, inside
  a double-quoted here-string, and ran it: `$(…)` in the words was run as a
  command. The words are an account's, a vendor's or a folder's name. `Push`
  now returns COM's error and `errNoPowershell`, and the caller shows the
  notification with `gateway.ShowDesktopOSNotification`, which hands the words
  over in the environment.

- Windows: Wails registers the activator at startup. Each push enters WinRT
  on one locked thread and leaves after releasing the objects. Both generated
  factory calls pass their COM receiver and release the factory. The XML and
  app id HSTRINGs are released after use (#12003).

go.mod's replace points here. Reapply both changes on an upstream update.
Check `TestToastStartsNoProgram`, `TestDesktopNotificationToastRunsNothing`
and the Windows tests in `wintoast` and `internal/winrt/ui/notifications`.
