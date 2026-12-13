// Tomoe's GNOME Shell helper. On Wayland an app can't send keystrokes to
// another app, read which window has focus, or own the clipboard without
// focus; the shell can. This exports a small D-Bus service on the session
// bus that the tomoe daemon calls:
//
//   SetClipboard(text)          put text on the clipboard
//   Paste(text) -> keys         set the clipboard, then press the paste
//                               keys for the focused window (Ctrl+Shift+V
//                               in a terminal, Ctrl+V elsewhere); returns
//                               the keys pressed, or "" if nothing has focus
//   FocusedWindow() -> (wmClass, title, pid)
//   WindowTitleForPid(pid) -> title   a titled window of that process
//   Version                     interface version (1)
//
// Nothing runs unless tomoe calls it. Written for the GNOME 45+ ESM API,
// which is unchanged through GNOME 50; bump "shell-version" in
// metadata.json for newer releases after a check.

import Clutter from 'gi://Clutter';
import Gio from 'gi://Gio';
import GLib from 'gi://GLib';
import St from 'gi://St';

import {Extension} from 'resource:///org/gnome/shell/extensions/extension.js';

const BUS_NAME = 'ai.sosuke.Tomoe.Shell';
const OBJECT_PATH = '/ai/sosuke/Tomoe/Shell';
const VERSION = 1;

const IFACE = `
<node>
  <interface name="ai.sosuke.Tomoe.Shell1">
    <method name="SetClipboard">
      <arg type="s" direction="in" name="text"/>
    </method>
    <method name="Paste">
      <arg type="s" direction="in" name="text"/>
      <arg type="s" direction="out" name="keys"/>
    </method>
    <method name="FocusedWindow">
      <arg type="s" direction="out" name="wmClass"/>
      <arg type="s" direction="out" name="title"/>
      <arg type="u" direction="out" name="pid"/>
    </method>
    <method name="WindowTitleForPid">
      <arg type="u" direction="in" name="pid"/>
      <arg type="s" direction="out" name="title"/>
    </method>
    <property name="Version" type="u" access="read"/>
  </interface>
</node>`;

// Window classes (or app ids) that paste with Ctrl+Shift+V. Matched on
// the lower-cased class; the same terminals tomoe knows on X11.
const TERMINALS = [
    'gnome-terminal', 'gnome-terminal-server', 'org.gnome.terminal',
    'org.gnome.console', 'kgx', 'org.gnome.ptyxis', 'ptyxis',
    'org.wezfurlong.wezterm', 'wezterm', 'kitty', 'alacritty', 'foot',
    'footclient', 'tilix', 'com.gexperts.tilix', 'terminator', 'xterm',
    'uxterm', 'urxvt', 'rxvt', 'konsole', 'org.kde.konsole', 'xfce4-terminal',
    'terminology', 'st', 'st-256color', 'guake', 'tilda', 'yakuake',
    'com.mitchellh.ghostty', 'ghostty', 'blackbox', 'com.raggesilver.blackbox',
    'contour', 'warp', 'dev.warp.warp', 'tabby', 'hyper', 'cool-retro-term',
];

function isTerminal(win) {
    const ids = [win.get_wm_class(), win.get_wm_class_instance(),
        win.get_gtk_application_id(), win.get_sandboxed_app_id?.()];
    return ids.some(id => id && TERMINALS.includes(id.toLowerCase()));
}

function clutterBackend() {
    // GNOME 47+ reaches the backend through the stage's context; 46 also
    // has the global getter.
    return global.stage?.context?.get_backend?.() ?? Clutter.get_default_backend();
}

class TomoeService {
    constructor() {
        const seat = clutterBackend().get_default_seat();
        this._keyboard = seat.create_virtual_device(Clutter.InputDeviceType.KEYBOARD_DEVICE);
        this._pending = 0;
    }

    destroy() {
        if (this._pending) {
            GLib.source_remove(this._pending);
            this._pending = 0;
        }
        this._keyboard = null;
    }

    get Version() {
        return VERSION;
    }

    SetClipboard(text) {
        St.Clipboard.get_default().set_text(St.ClipboardType.CLIPBOARD, text);
    }

    Paste(text) {
        this.SetClipboard(text);
        const win = global.display.get_focus_window();
        if (!win)
            return '';
        const keys = isTerminal(win)
            ? [Clutter.KEY_Control_L, Clutter.KEY_Shift_L, Clutter.KEY_V]
            : [Clutter.KEY_Control_L, Clutter.KEY_v];
        // Let the new clipboard owner settle before the app asks for it.
        if (this._pending)
            GLib.source_remove(this._pending);
        this._pending = GLib.timeout_add(GLib.PRIORITY_DEFAULT, 40, () => {
            this._pending = 0;
            this._tap(keys);
            return GLib.SOURCE_REMOVE;
        });
        return keys.length === 3 ? 'ctrl+shift+v' : 'ctrl+v';
    }

    FocusedWindow() {
        const win = global.display.get_focus_window();
        if (!win)
            return ['', '', 0];
        return [win.get_wm_class() ?? '', win.get_title() ?? '', win.get_pid() > 0 ? win.get_pid() : 0];
    }

    WindowTitleForPid(pid) {
        for (const actor of global.get_window_actors()) {
            const win = actor.get_meta_window();
            if (win && win.get_pid() === pid) {
                const title = win.get_title();
                if (title)
                    return title;
            }
        }
        return '';
    }

    _tap(keys) {
        if (!this._keyboard)
            return;
        let t = GLib.get_monotonic_time();
        for (const k of keys)
            this._keyboard.notify_keyval(t++, k, Clutter.KeyState.PRESSED);
        for (const k of [...keys].reverse())
            this._keyboard.notify_keyval(t++, k, Clutter.KeyState.RELEASED);
    }
}

export default class TomoeExtension extends Extension {
    enable() {
        this._service = new TomoeService();
        this._dbus = Gio.DBusExportedObject.wrapJSObject(IFACE, this._service);
        this._dbus.export(Gio.DBus.session, OBJECT_PATH);
        this._nameId = Gio.bus_own_name_on_connection(Gio.DBus.session, BUS_NAME,
            Gio.BusNameOwnerFlags.REPLACE, null, null);
    }

    disable() {
        if (this._nameId) {
            Gio.bus_unown_name(this._nameId);
            this._nameId = 0;
        }
        this._dbus?.unexport();
        this._dbus = null;
        this._service?.destroy();
        this._service = null;
    }
}
