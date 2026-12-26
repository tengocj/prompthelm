#!/usr/bin/env python3
"""Regenerate the privacy-safe README GIFs from PromptHelm's offline demo.

Usage (optional developer tool; requires Pillow and wcwidth):
    go build -o bin/prompthelm ./cmd/prompthelm
    python3 scripts/record-readme-gifs.py bin/prompthelm docs/media

The script runs the real binary in a clean, isolated environment against a
synthetic calculator workspace. It records only the TUI viewport into a small
terminal emulator and never captures shell history, titles, or desktop pixels.
"""
import codecs
import hashlib
import os
import pty
import fcntl
import select
import shutil
import struct
import subprocess
import sys
import tempfile
import termios
import time
from PIL import Image, ImageDraw, ImageFont
from wcwidth import wcwidth

COLS, ROWS = 96, 28
FONT_CANDIDATES = [
    "/System/Library/Fonts/Menlo.ttc",
    "/usr/share/fonts/truetype/dejavu/DejaVuSansMono.ttf",
    "/usr/share/fonts/dejavu/DejaVuSansMono.ttf",
]
FONT_SIZE = 15
DEFAULT_FG = (216, 222, 233)
DEFAULT_BG = (13, 17, 23)
BASE16 = [(0,0,0),(205,49,49),(13,188,121),(209,154,102),(36,114,200),(188,63,188),(17,168,205),(229,229,229),
          (102,102,102),(241,76,76),(35,209,139),(245,182,121),(59,142,234),(214,112,214),(41,184,219),(255,255,255)]


class Cell:
    __slots__ = ("ch", "fg", "bg", "bold", "dim", "underline", "reverse")

    def __init__(self, ch=" "):
        self.ch = ch
        self.fg = self.bg = None
        self.bold = self.dim = self.underline = self.reverse = False


class Emu:
    """Minimal ANSI/VT screen buffer for Bubble Tea's full-screen TUI output."""

    def __init__(self, cols, rows):
        self.cols, self.rows = cols, rows
        self.grid = [[Cell() for _ in range(cols)] for _ in range(rows)]
        self.r = self.c = 0
        self.fg = self.bg = None
        self.bold = self.dim = self.underline = self.reverse = False
        self.top, self.bottom = 0, rows - 1
        self.saved = (0, 0)
        self.dec = codecs.getincrementaldecoder("utf-8")("replace")
        self.pending = ""

    def blankcell(self):
        c = Cell(" ")
        c.fg, c.bg = self.fg, self.bg
        c.bold, c.dim, c.underline, c.reverse = self.bold, self.dim, self.underline, self.reverse
        return c

    def blank_line(self):
        return [self.blankcell() for _ in range(self.cols)]

    def scroll_up(self):
        del self.grid[self.top]
        self.grid.insert(self.bottom, self.blank_line())

    def scroll_down(self):
        del self.grid[self.bottom]
        self.grid.insert(self.top, self.blank_line())

    def newline(self):
        if self.r == self.bottom:
            self.scroll_up()
        elif self.r < self.rows - 1:
            self.r += 1

    def feed(self, data):
        s = self.pending + self.dec.decode(data)
        self.pending = ""
        i = 0
        while i < len(s):
            ch = s[i]
            if ch == "\x1b":
                i = self.escape(s, i)
            elif ch == "\r":
                self.c = 0; i += 1
            elif ch == "\n":
                self.newline(); i += 1
            elif ch == "\b":
                self.c = max(0, self.c - 1); i += 1
            elif ch == "\t":
                self.c = min(self.cols - 1, ((self.c // 8) + 1) * 8); i += 1
            elif ord(ch) < 32:
                i += 1
            else:
                self.put(ch); i += 1

    def escape(self, s, i):
        if i + 1 >= len(s):
            self.pending = s[i:]; return len(s)
        n = s[i + 1]
        if n == "[":
            j = i + 2
            while j < len(s) and not ("@" <= s[j] <= "~"):
                j += 1
            if j >= len(s):
                self.pending = s[i:]; return len(s)
            self.csi(s[i + 2:j], s[j])
            return j + 1
        if n in ("]", "P", "^", "_"):
            j = i + 2
            while j < len(s):
                if n == "]" and s[j] == "\x07":
                    return j + 1
                if s[j] == "\x1b" and j + 1 < len(s) and s[j + 1] == "\\":
                    return j + 2
                j += 1
            self.pending = s[i:]
            return len(s)
        if n in "()*+":
            if i + 3 > len(s):
                self.pending = s[i:]; return len(s)
            return i + 3
        if n == "7":
            self.saved = (self.r, self.c); return i + 2
        if n == "8":
            self.r, self.c = self.saved; return i + 2
        if n == "M":
            if self.r == self.top:
                self.scroll_down()
            elif self.r > 0:
                self.r -= 1
            return i + 2
        if n == "D":
            self.newline(); return i + 2
        if n == "E":
            self.c = 0; self.newline(); return i + 2
        if n == "c":
            self.__init__(self.cols, self.rows); return i + 2
        return i + 2

    def csi(self, params, final):
        priv = params.startswith("?")
        if priv:
            params = params[1:]
        nums = []
        if params:
            for part in params.replace(":", ";").split(";"):
                try:
                    nums.append(int(part))
                except ValueError:
                    nums.append(0)

        def arg(idx, default=1):
            return nums[idx] if idx < len(nums) and nums[idx] != 0 else default

        if final == "m":
            self.sgr(nums)
        elif final in ("H", "f"):
            self.r = min(self.rows - 1, max(0, arg(0) - 1))
            self.c = min(self.cols - 1, max(0, arg(1) - 1))
        elif final == "A":
            self.r = max(self.top, self.r - arg(0))
        elif final == "B":
            self.r = min(self.bottom, self.r + arg(0))
        elif final == "C":
            self.c = min(self.cols - 1, self.c + arg(0))
        elif final == "D":
            self.c = max(0, self.c - arg(0))
        elif final == "E":
            self.r = min(self.bottom, self.r + arg(0)); self.c = 0
        elif final == "F":
            self.r = max(self.top, self.r - arg(0)); self.c = 0
        elif final in ("G", "`"):
            self.c = min(self.cols - 1, max(0, arg(0) - 1))
        elif final == "d":
            self.r = min(self.rows - 1, max(0, arg(0) - 1))
        elif final == "J":
            mode = nums[0] if nums else 0
            if mode in (2, 3):
                for y in range(self.rows):
                    self.grid[y] = self.blank_line()
            elif mode == 0:
                for x in range(self.c, self.cols):
                    self.grid[self.r][x] = self.blankcell()
                for y in range(self.r + 1, self.rows):
                    self.grid[y] = self.blank_line()
            elif mode == 1:
                for y in range(self.r):
                    self.grid[y] = self.blank_line()
                for x in range(self.c + 1):
                    self.grid[self.r][x] = self.blankcell()
        elif final == "K":
            mode = nums[0] if nums else 0
            if mode == 0:
                for x in range(self.c, self.cols):
                    self.grid[self.r][x] = self.blankcell()
            elif mode == 1:
                for x in range(self.c + 1):
                    self.grid[self.r][x] = self.blankcell()
            elif mode == 2:
                self.grid[self.r] = self.blank_line()
        elif final == "X":
            for x in range(self.c, min(self.cols, self.c + arg(0))):
                self.grid[self.r][x] = self.blankcell()
        elif final == "P":
            row = self.grid[self.r]
            del row[self.c:self.c + arg(0)]
            while len(row) < self.cols:
                row.append(self.blankcell())
        elif final == "@":
            row = self.grid[self.r]
            for _ in range(arg(0)):
                row.insert(self.c, self.blankcell())
            del row[self.cols:]
        elif final == "L":
            for _ in range(arg(0)):
                del self.grid[self.bottom]
                self.grid.insert(self.r, self.blank_line())
        elif final == "M":
            for _ in range(arg(0)):
                del self.grid[self.r]
                self.grid.insert(self.bottom, self.blank_line())
        elif final == "S":
            for _ in range(arg(0)):
                self.scroll_up()
        elif final == "T":
            for _ in range(arg(0)):
                self.scroll_down()
        elif final == "r":
            self.top = nums[0] - 1 if len(nums) > 0 and nums[0] > 0 else 0
            self.bottom = nums[1] - 1 if len(nums) > 1 and nums[1] > 0 else self.rows - 1
            self.r = self.c = 0
        elif final == "s":
            self.saved = (self.r, self.c)
        elif final == "u":
            self.r, self.c = self.saved
        elif final == "h" and priv and 1049 in nums:
            for y in range(self.rows):
                self.grid[y] = self.blank_line()
            self.r = self.c = 0

    def sgr(self, nums):
        if not nums:
            nums = [0]
        i = 0
        while i < len(nums):
            n = nums[i]
            if n == 0:
                self.fg = self.bg = None
                self.bold = self.dim = self.underline = self.reverse = False
            elif n == 1:
                self.bold = True
            elif n == 2:
                self.dim = True
            elif n == 4:
                self.underline = True
            elif n == 7:
                self.reverse = True
            elif n == 22:
                self.bold = self.dim = False
            elif n == 24:
                self.underline = False
            elif n == 27:
                self.reverse = False
            elif 30 <= n <= 37:
                self.fg = ("idx", n - 30)
            elif n == 39:
                self.fg = None
            elif 40 <= n <= 47:
                self.bg = ("idx", n - 40)
            elif n == 49:
                self.bg = None
            elif 90 <= n <= 97:
                self.fg = ("idx", n - 90 + 8)
            elif 100 <= n <= 107:
                self.bg = ("idx", n - 100 + 8)
            elif n in (38, 48) and i + 1 < len(nums):
                isfg = n == 38
                mode = nums[i + 1]
                col = None
                if mode == 5 and i + 2 < len(nums):
                    col = ("idx", nums[i + 2]); i += 2
                elif mode == 2 and i + 4 < len(nums):
                    col = ("rgb", nums[i + 2], nums[i + 3], nums[i + 4]); i += 4
                if isfg:
                    self.fg = col
                else:
                    self.bg = col
            i += 1

    def put(self, ch):
        w = wcwidth(ch)
        if w < 0:
            w = 1
        if w == 0:
            if self.c > 0:
                self.grid[self.r][self.c - 1].ch += ch
            return
        if self.c >= self.cols:
            self.c = 0
            self.newline()
        if w == 2 and self.c == self.cols - 1:
            self.grid[self.r][self.c] = self.blankcell()
            self.c = 0
            self.newline()
        cell = Cell(ch)
        cell.fg, cell.bg = self.fg, self.bg
        cell.bold, cell.dim, cell.underline, cell.reverse = self.bold, self.dim, self.underline, self.reverse
        self.grid[self.r][self.c] = cell
        if w == 2 and self.c + 1 < self.cols:
            cont = self.blankcell()
            cont.ch = ""
            self.grid[self.r][self.c + 1] = cont
        self.c += w

    def text(self):
        return "\n".join("".join(c.ch for c in row).rstrip() for row in self.grid)

    def snapshot(self):
        return tuple(tuple((c.ch, c.fg, c.bg, c.bold, c.dim, c.underline, c.reverse) for c in row) for row in self.grid)


class Session:
    def __init__(self, argv, cwd, env, cols=COLS, rows=ROWS):
        self.master, slave = pty.openpty()
        fcntl.ioctl(slave, termios.TIOCSWINSZ, struct.pack("HHHH", rows, cols, 0, 0))
        self.proc = subprocess.Popen(argv, cwd=cwd, env=env, stdin=slave, stdout=slave, stderr=slave,
                                     close_fds=True, preexec_fn=os.setsid)
        os.close(slave)
        self.emu = Emu(cols, rows)

    def pump(self, duration=0.0):
        end = time.time() + duration
        while True:
            timeout = max(0, end - time.time()) if duration > 0 else 0.05
            ready, _, _ = select.select([self.master], [], [], timeout if duration > 0 else 0.05)
            if ready:
                try:
                    data = os.read(self.master, 65536)
                except OSError:
                    data = b""
                if data:
                    self.emu.feed(data)
                    continue
                break
            if duration <= 0 or time.time() >= end:
                break

    def wait(self, text, timeout=6.0):
        end = time.time() + timeout
        while time.time() < end:
            self.pump(0.05)
            if text in self.emu.text():
                return True
        raise SystemExit("timed out waiting for %r:\n%s" % (text, self.emu.text()))

    def send(self, data):
        if isinstance(data, str):
            data = data.encode()
        os.write(self.master, data)

    def close(self):
        try:
            self.send("\x03")
            self.proc.wait(timeout=2)
        except Exception:
            self.proc.kill()
        try:
            os.close(self.master)
        except OSError:
            pass


def xterm(i):
    if i < 16:
        return BASE16[i]
    if i < 232:
        i -= 16
        r, g, b = i // 36, (i % 36) // 6, i % 6
        vals = [0, 95, 135, 175, 215, 255]
        return (vals[r], vals[g], vals[b])
    v = min(255, 8 + (i - 232) * 10)
    return (v, v, v)


def color(c):
    if c is None:
        return None
    if c[0] == "rgb":
        return c[1], c[2], c[3]
    return xterm(c[1])


class Renderer:
    def __init__(self, cols, rows):
        self.cols, self.rows = cols, rows
        font_path = next((p for p in FONT_CANDIDATES if os.path.exists(p)), None)
        if not font_path:
            raise SystemExit("no monospace font found; edit FONT_CANDIDATES")
        self.fonts = {
            False: ImageFont.truetype(font_path, FONT_SIZE, index=0),
            True: ImageFont.truetype(font_path, FONT_SIZE, index=1),
        }
        self.cw = max(1, int(round(self.fonts[False].getlength("M"))))
        self.lh = int(round(FONT_SIZE * 1.2))
        self.width, self.height = cols * self.cw, rows * self.lh
        self.cache = {}

    def render(self, snap):
        key = hashlib.sha1(repr(snap).encode()).hexdigest()
        if key in self.cache:
            return self.cache[key]
        img = Image.new("RGB", (self.width, self.height), DEFAULT_BG)
        d = ImageDraw.Draw(img)
        for y, row in enumerate(snap):
            x = 0
            while x < self.cols:
                cell = row[x]
                bg = color(cell[1]) if cell[6] and color(cell[1]) is not None else color(cell[2])
                if bg is None:
                    bg = DEFAULT_BG
                x0 = x
                x += 1
                while x < self.cols:
                    c2 = row[x]
                    bg2 = color(c2[1]) if c2[6] and color(c2[1]) is not None else color(c2[2])
                    if bg2 is None:
                        bg2 = DEFAULT_BG
                    if bg2 != bg:
                        break
                    x += 1
                if bg != DEFAULT_BG:
                    d.rectangle([x0 * self.cw, y * self.lh, x * self.cw - 1, (y + 1) * self.lh - 1], fill=bg)
            for x, cell in enumerate(row):
                ch = cell[0]
                if not ch or ch == " ":
                    continue
                fg, bg = color(cell[1]), color(cell[2])
                bold, dim, under, rev = cell[3], cell[4], cell[5], cell[6]
                if rev:
                    fg, bg = (bg if bg is not None else DEFAULT_FG), (fg if fg is not None else DEFAULT_BG)
                if fg is None:
                    fg = DEFAULT_FG
                if dim:
                    base = bg if bg is not None else DEFAULT_BG
                    fg = tuple(int(fg[k] * 0.55 + base[k] * 0.45) for k in range(3))
                d.text((x * self.cw, y * self.lh), ch, font=self.fonts[bool(bold)], fill=fg)
                if under:
                    d.line([x * self.cw, y * self.lh + self.lh - 2,
                            x * self.cw + self.cw * max(1, len(ch)), y * self.lh + self.lh - 2], fill=fg)
        self.cache[key] = img
        return img


class Recorder:
    def __init__(self):
        self.frames = []
        self.last_key = None
        self.texts = []

    def add(self, snap, dur_ms):
        key = hashlib.sha1(repr(snap).encode()).hexdigest()
        if self.last_key == key and self.frames:
            s, d = self.frames[-1]
            self.frames[-1] = (s, d + dur_ms)
        else:
            self.frames.append((snap, dur_ms))
            self.last_key = key


def clean_env(base):
    home = os.path.join(base, "home")
    os.makedirs(home, exist_ok=True)
    return {
        "HOME": home,
        "PROMPTHELM_CONFIG_DIR": os.path.join(base, "cfg"),
        "PROMPTHELM_DATA_DIR": os.path.join(base, "data"),
        "XDG_CONFIG_HOME": os.path.join(base, "xdgcfg"),
        "XDG_DATA_HOME": os.path.join(base, "xdgdata"),
        "PATH": "/usr/bin:/bin",
        "TERM": "xterm-256color",
        "COLORTERM": "truecolor",
        "LANG": "en_US.UTF-8",
        "LC_ALL": "en_US.UTF-8",
        "TZ": "UTC",
        "PROMPTHELM_DARK_BACKGROUND": "1",
    }


def make_workspace():
    ws = "/tmp/prompthelm-demo/calculator"
    shutil.rmtree(ws, ignore_errors=True)
    os.makedirs(ws, exist_ok=True)
    with open(os.path.join(ws, "calc.go"), "w") as f:
        f.write("package calc\n\nfunc Add(a, b int) int { return a + b }\n")
    return ws


def start(binary, base):
    ws = make_workspace()
    s = Session([binary, "--demo", "--dir", ws], ws, clean_env(base))
    s.wait("What should we build?", 8)
    s.pump(0.25)
    return s


def hold(rec, s, ms):
    s.pump(0.12)
    rec.add(s.emu.snapshot(), ms)


def type_text(rec, s, text, fps=12, per_char=0.018):
    frame_dt = 1.0 / fps
    next_cap = time.time()
    for ch in text:
        s.send(ch)
        time.sleep(per_char)
        now = time.time()
        if now >= next_cap:
            rec.add(s.emu.snapshot(), int(1000 / fps))
            next_cap = now + frame_dt
        s.pump(0)
    s.pump(0.15)
    rec.add(s.emu.snapshot(), int(1000 / fps))


def record_run(rec, s, done_text, timeout=10.0, fps=10, tail=1.2):
    interval = 1.0 / fps
    start_t = time.time()
    done_at = None
    next_cap = start_t
    while True:
        s.pump(0.02)
        now = time.time()
        if done_at is None and done_text in s.emu.text():
            done_at = now
        if now >= next_cap:
            rec.add(s.emu.snapshot(), int(interval * 1000))
            next_cap += interval
        if done_at is not None and now - done_at >= tail:
            break
        if done_at is None and now - start_t > timeout:
            raise SystemExit("run timeout waiting for %r:\n%s" % (done_text, s.emu.text()))
    s.pump(0.15)
    rec.add(s.emu.snapshot(), 900)


def prepare_completed(binary, base):
    ws = make_workspace()
    s = Session([binary, "--demo", "--dir", ws], ws, clean_env(base))
    s.wait("What should we build?", 8)
    s.send("\r")
    s.wait("Your answer")
    s.send("Use table tests and handle division by zero.\r")
    s.wait("Review the execution brief")
    s.send("a")
    s.wait("Approve execution")
    s.send("\r")
    s.wait("Run completed", 10)
    s.pump(0.2)
    return s


def flow_quickstart(binary, base):
    s = start(binary, base)
    rec = Recorder()
    hold(rec, s, 1800)
    s.send("\r")
    s.wait("Your answer")
    s.pump(0.25)
    hold(rec, s, 1600)
    type_text(rec, s, "Use table tests and handle division by zero.")
    hold(rec, s, 900)
    s.send("\r")
    s.wait("Review the execution brief")
    s.pump(0.25)
    hold(rec, s, 2200)
    s.send("a")
    s.wait("Approve execution")
    s.pump(0.25)
    hold(rec, s, 2200)
    s.send("\r")
    s.pump(0.05)
    rec.add(s.emu.snapshot(), 120)
    record_run(rec, s, "Run completed")
    s.close()
    return rec


def flow_inspect(binary, base):
    s = prepare_completed(binary, base)
    rec = Recorder()
    hold(rec, s, 1700)
    s.send("f")
    s.wait("Filter timeline events")
    s.pump(0.2)
    hold(rec, s, 1300)
    s.send("3")
    s.pump(0.2)
    hold(rec, s, 800)
    s.send("\r")
    s.pump(0.25)
    hold(rec, s, 1800)
    s.send("3")
    s.wait("Reported results:")
    s.pump(0.2)
    hold(rec, s, 2300)
    s.send("4")
    s.wait("REPORTED FILE EVENTS")
    s.pump(0.2)
    hold(rec, s, 2300)
    s.send("s")
    s.wait("Run summary")
    s.pump(0.2)
    hold(rec, s, 2600)
    s.close()
    return rec


def flow_followup(binary, base):
    s = prepare_completed(binary, base)
    rec = Recorder()
    hold(rec, s, 1500)
    s.send("u")
    s.wait("Follow up ·")
    s.pump(0.2)
    hold(rec, s, 1200)
    s.send("\x04")
    s.wait("View: detailed technical")
    s.pump(0.15)
    hold(rec, s, 1300)
    s.send("\x04")
    s.wait("View: simple")
    s.pump(0.15)
    hold(rec, s, 700)
    type_text(rec, s, "Make the zero guard return an explicit error.")
    hold(rec, s, 700)
    s.send("\r")
    s.wait("Review the execution brief")
    s.pump(0.2)
    hold(rec, s, 1900)
    s.send("a")
    s.wait("Approve execution")
    s.pump(0.2)
    hold(rec, s, 1900)
    s.send("\r")
    s.pump(0.05)
    rec.add(s.emu.snapshot(), 120)
    record_run(rec, s, "Run completed", tail=1.2)
    s.close()
    return rec


def privacy_audit(rec, name):
    text = "\n".join("".join(c[0] for c in row) for snap, _ in rec.frames for row in snap)
    lower = text.lower()
    forbidden = ["/users/", "/home/", "/private/var/folders", "api_key", "sk-"]
    for needle in forbidden:
        if needle in lower:
            raise SystemExit("%s GIF contains private marker %r" % (name, needle))
    if "demo/synthetic" not in text:
        raise SystemExit("%s GIF does not show the synthetic demo model" % name)


def save_gif(rec, renderer, out_path, colors=128):
    imgs = [renderer.render(snap) for snap, _ in rec.frames]
    durs = [dur for _, dur in rec.frames]
    idxs = sorted(set([0, len(imgs) - 1] + [int(i * (len(imgs) - 1) / 11) for i in range(12)]))
    montage = Image.new("RGB", (imgs[0].width, imgs[0].height * len(idxs)), DEFAULT_BG)
    for n, i in enumerate(idxs):
        montage.paste(imgs[i], (0, n * imgs[0].height))
    palette = montage.quantize(colors=colors, method=Image.Quantize.MEDIANCUT)
    pframes = [im.quantize(palette=palette, dither=Image.Dither.NONE) for im in imgs]
    pframes[0].save(out_path, save_all=True, append_images=pframes[1:], duration=durs,
                    loop=0, optimize=True, disposal=2)
    return len(imgs), sum(durs), os.path.getsize(out_path)


def main():
    if len(sys.argv) != 3:
        raise SystemExit("usage: record-readme-gifs.py BINARY OUTDIR")
    binary, outdir = sys.argv[1], sys.argv[2]
    os.makedirs(outdir, exist_ok=True)
    root = tempfile.mkdtemp(prefix="ph-record-")
    renderer = Renderer(COLS, ROWS)
    try:
        for name, fn in [("guided-demo", flow_quickstart), ("inspect-run", flow_inspect), ("follow-up", flow_followup)]:
            base = os.path.join(root, name)
            os.makedirs(base, exist_ok=True)
            rec = fn(binary, base)
            privacy_audit(rec, name)
            path = os.path.join(outdir, name + ".gif")
            frames, ms, size = save_gif(rec, renderer, path)
            print("%s: %d frames, %.1fs, %d bytes, %dx%d" %
                  (path, frames, ms / 1000.0, size, renderer.width, renderer.height))
    finally:
        shutil.rmtree(root, ignore_errors=True)
        shutil.rmtree("/tmp/prompthelm-demo", ignore_errors=True)


if __name__ == "__main__":
    main()
