# Phone Remote

Use an Android phone as the touch screen, mouse and keyboard of a Windows 10 or 11 PC on the same network. The phone shows the PC's live screen. There is no account and no cloud service: the phone talks straight to the PC.

> [!WARNING]
> **There is no password and no encryption.** While Phone Remote is running, anyone who can reach the PC over the network can see its screen and control its mouse and keyboard, which amounts to full control of your Windows account. What you type from the phone, passwords included, crosses the network unencrypted.
>
> Use it only on a private network where you trust every device. Do not use it on public, guest, school or office Wi-Fi, and never forward its port to the internet. Choose **Quit** from the tray icon when you are not using it.

## Download

- [**PhoneRemote.exe**](https://github.com/alifa26/phone-remote/raw/main/download/PhoneRemote.exe) for the PC. The Android app is inside it, so this is all you need.
- [PhoneRemote.apk](https://github.com/alifa26/phone-remote/raw/main/download/PhoneRemote.apk), the Android app on its own.

You are welcome to copy, change and share the code: see [Build](#build) and the [licence](#licence).

## Features

- **Real touch:** Windows receives real finger touches, so swiping, holding and pinching work as on a touch screen.
- **Mouse mode**, where the pointer goes where you touch, and **touchpad mode**, where the finger pushes it.
- The phone's keyboard opens by itself when you tap a text box on the PC.
- Click, right-click, drag, scroll, and zoom in on the picture.
- Typing in any language and with emoji, plus Ctrl, Alt, Shift, Win, arrow and function keys.
- Buttons for common shortcuts, volume and media.
- Several screens, with a button to switch between them.
- Only the changed parts of the screen are sent, to keep the delay low.
- One small program on the PC. The phone can use its browser or the Android app.

## Set up

1. [Download](#download) `PhoneRemote.exe`, or [build it](#build).
2. Put it somewhere permanent and open it. It is not signed by a known publisher, so Windows may warn you: choose **More info**, then **Run anyway**.
3. If Windows Firewall asks, choose **Allow**.
4. Scan the code on the page that opens. The remote starts in the phone's browser.
5. For the Android app, tap the menu button on the phone, then **Get the Android app**. It finds the PC by itself. It needs Android 8 or newer, and Android may warn about apps from outside the Play Store.

Turn on **Start with Windows** on the PC page to have it ready at every sign-in. Remember the warning above if you do.

## Use

The button next to the zoom buttons changes the mode.

| On the phone | Touch mode | Mouse mode | Touchpad mode |
|---|---|---|---|
| Tap | Touch | Click where you tap | Click where the pointer is |
| Slide | Swipe, usually scrolls | Pointer follows your finger | Push the pointer |
| Hold, let go | Usually right-click | Right-click | Right-click |
| Hold, then slide | Depends on the program | Drag or select | Drag or select |
| Two-finger tap | Two-finger touch | Right-click | Right-click |
| Two-finger slide | Two-finger touch | Scroll | Scroll |
| Pinch | Zoom in the PC program, if it can | Zoom the phone's view | Zoom the phone's view |

Touch mode is the default. Some older programs handle touch badly: use mouse mode for those, and for selecting text precisely.

In touch and mouse mode, **−** and **+** zoom the phone's view. While it is zoomed in, two fingers move it. In mouse mode, the strip on the right then scrolls the PC.

The phone's keyboard opens when you tap a text box, and closes when you tap elsewhere. Some programs do not tell Windows about their text boxes: use the keyboard button there. You can turn this off with **Open keyboard by itself** in the phone's menu.

To disconnect, use **Disconnect** in the phone's menu, or **Disconnect the phone** on the PC page or tray icon. The phone can connect again at any time. To keep everyone out, quit Phone Remote on the PC.

## Good to know

- Windows does not let ordinary programs touch the lock screen or admin prompts. To control programs that run as administrator, right-click the tray icon and choose **Restart as administrator**.
- If the phone can't connect, use **Allow in firewall** on the PC page. It opens the firewall for your local network only. Guest Wi-Fi often blocks devices from seeing each other.
- If the picture lags, set **Picture** to **Fast** in the phone's menu. 5 GHz Wi-Fi, or a cable for the PC, also helps.
- While a phone is connected, the PC and its screen stay awake. Input from the phone counts as normal activity in Windows.
- To update, open the new `PhoneRemote.exe`. It closes the old one by itself.
- Phone Remote uses TCP port 8765 (up to 8774 if that is taken) and UDP port 8765. Its log is `%LOCALAPPDATA%\PhoneRemote\log.txt`.

## Build

| Folder | What it holds |
|---|---|
| `windows/` | The PC program, in Go. `web/` has the phone and PC pages, `winres/` the icon and manifest |
| `download/` | The ready-built program and Android app, version 1.3 |
| `android/` | The Android app, in Java: it finds the PC and shows the phone page |

**Only the PC program.** You need [Go](https://go.dev) (version in `windows/go.mod`). In `windows/`, on any system:

```
GOOS=windows go build -ldflags "-H windowsgui" -o PhoneRemote.exe .
```

**With the Android app inside.** You also need a JDK, `zip`, and the Android SDK with platform 35 and build-tools 35.0.1. On Linux, macOS or WSL:

```
export ANDROID_HOME=/path/to/android-sdk
export SIGNING_PASS=choose-a-password
./build.sh
```

The first build creates your own signing key, `android/signing.jks`. Keep it: Android only installs updates signed with the same key. Git ignores it. An app you build has a different key from the one in `download/`, so uninstall that one from the phone first.

Run the tests on Windows with `go test ./...` in `windows/`. With `PHONE_REMOTE_DESKTOP=1` set they also touch a real window. After changing the icon or manifest, run [`go-winres make`](https://github.com/tc-hib/go-winres) there.

## Licence

[MIT](LICENSE): anyone may use, copy, change and share this, as long as the licence text stays with it. Licences of the included software are in [THIRD_PARTY_LICENSES.md](THIRD_PARTY_LICENSES.md).
