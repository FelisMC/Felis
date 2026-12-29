#!/usr/bin/env python3
"""Real Minecraft clients for software.sh and players.sh: HeadlessMC starts them, authlib-injector sends them to the lab's account server.
LAB_CLIENT is the folder of one client, so that several run at once; LAB_MINECRAFT holds the game files they share."""
import glob, json, os, re, shutil, signal, socket, subprocess, sys, threading, time, urllib.parse, urllib.request

import software
from software import ACCOUNTS, log

ROOT = os.environ.get("LAB_CLIENT", "/var/lib/lab/client")
NAME = os.path.basename(ROOT)
MINECRAFT = os.environ.get("LAB_MINECRAFT", f"{ROOT}/minecraft")
PROCESS = f"{ROOT}/authlib-injector.jar"
HMC = "https://github.com/headlesshq/headlessmc/releases/download/3.0.0-RC9/headlessmc.jar"
SPECIFICS = "https://github.com/headlesshq/hmc-specifics/releases/download/3.0.1/hmc-specifics-{}-3.0.1-{}-release.jar"
AUTHLIB = "https://github.com/yushijinhun/authlib-injector/releases/download/v1.2.8/authlib-injector-1.2.8.jar"
MODRINTH = "https://api.modrinth.com/v2/project/{}/version?loaders={}&game_versions={}"
GAME, OUTPUT, INPUT = f"{ROOT}/game", f"{ROOT}/out/client.txt", f"{ROOT}/input"
CONTROL = f"{GAME}/mods/hmc-specifics.jar"
PICTURES = f"{os.path.dirname(ROOT)}/out"
READY = r"Screen: \S*(MainMenu|TitleScreen|class_442)"  # the last one is Fabric's name of it
CODE = r"(?:Code|code|绑定码)\W{1,12}([A-Z0-9]{4,12})\b"


def get(url):
    with urllib.request.urlopen(urllib.request.Request(url, headers={"User-Agent": "lab-check/1"}), timeout=90) as res:
        return res.read()


def fetch(url, path):
    for attempt in range(4):
        try:
            data = get(url)
            break
        except OSError as err:
            if attempt == 3 or getattr(err, "code", 0) == 404:
                raise
            time.sleep(5)
    os.makedirs(os.path.dirname(path), exist_ok=True)
    with open(path, "wb") as f:
        f.write(data)
    print(os.path.basename(path), len(data))


def mods(loader, version, target, *slugs):
    """Downloads the newest file of each project for this loader and version, with everything it requires."""
    todo, seen = list(slugs), set()
    while todo:
        project = todo.pop()
        if project in seen:
            continue
        seen.add(project)
        rows = json.loads(get(MODRINTH.format(project, *(urllib.parse.quote(json.dumps([v])) for v in (loader, version)))))
        if not rows:
            sys.exit(f"{project} has no file for {loader} {version}")
        file = next((f for f in rows[0]["files"] if f["primary"]), rows[0]["files"][0])
        fetch(file["url"], os.path.join(target, file["filename"]))
        todo += [d["project_id"] for d in rows[0]["dependencies"] if d["dependency_type"] == "required" and d["project_id"]]


def java(major):
    return os.environ[f"JAVA_HOME_{major}_X64"]


def headlessmc(*args, **kwargs):
    # Minecraft 26 asks SDL for an sRGB window, which the virtual screen offers through EGL only.
    env = dict(os.environ, HMC_FILES_LOCATION=f"{ROOT}/hmc", SDL_VIDEO_FORCE_EGL="1")
    return [f"{java(25)}/bin/java", "-jar", f"{ROOT}/headlessmc.jar", *args], dict(cwd=ROOT, env=env, **kwargs)


def sign_in(player):
    """Answers each question of the login after it appears, because the launcher drops lines that arrive earlier."""
    command, options = headlessmc("account", "-p", "yggdrasil", "login", stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
    process, said = subprocess.Popen(command, **options), b""
    signal.alarm(120)
    for question, answer in ((b"server url", ACCOUNTS), (b"sername", player), (b"assword", "lab")):
        while question not in said:
            byte = process.stdout.read(1)
            if not byte:
                sys.exit(f"the login ended before it asked for {question}: {said}")
            said += byte
        said = b""
        time.sleep(0.5)
        process.stdin.write(f"{answer}\n".encode())
        process.stdin.flush()
    rest = process.communicate()[0].decode(errors="replace")
    signal.alarm(0)
    print("signed in ->", process.returncode, rest[-2000:])
    if process.returncode:
        sys.exit(1)


def once(*args):
    command, options = headlessmc(*args, stdin=subprocess.DEVNULL, text=True, capture_output=True, timeout=900)
    for _ in range(3):  # single files of a download come back empty at times
        done = subprocess.run(command, **options)
        print("$", *args, "->", done.returncode)
        print((done.stdout + done.stderr)[-3000:])
        if not done.returncode:
            return
        time.sleep(10)
    sys.exit(1)


def install(loader, version, player, mod_dir):
    """Prepares a client with the mods and an account of the lab's account server."""
    fetch(HMC, f"{ROOT}/headlessmc.jar")
    fetch(AUTHLIB, PROCESS)
    for folder in ("hmc", "out", "game/mods"):
        os.makedirs(f"{ROOT}/{folder}", exist_ok=True)
    settings = {
        "hmc.java.versions": ",".join(java(v) for v in (8, 17, 21, 25)), "hmc.files.game": GAME, "hmc.files.game-for-each-version": "false",
        "hmc.files.mc": MINECRAFT, "hmc.jline.enabled": "false", "hmc.assets.dummy": "true", "hmc.updater.enabled": "false",
        "hmc.auth.yggdrasil.url": ACCOUNTS, "hmc.xvfb.check": "true"}
    with open(f"{ROOT}/hmc/config.properties", "w") as f:
        f.writelines(f"{k}={v}\n" for k, v in settings.items())
    with open(f"{GAME}/options.txt", "w") as f:
        f.write("onboardAccessibility:false\npauseOnLostFocus:false\nnarrator:0\nskipMultiplayerWarning:true\njoinedFirstServer:true\nrenderDistance:4\nmaxFps:10\nlang:en_us\n")
    for file in glob.glob(f"{mod_dir}/*.jar"):
        os.link(file, f"{GAME}/mods/{os.path.basename(file)}")
    sign_in(player)
    equip(loader, version)


def equip(loader, version):
    """Gives the client another version of the game, with the mod that takes commands where one exists."""
    leave()
    if controlled():
        os.remove(CONTROL)
    try:
        fetch(SPECIFICS.format(version, "lexforge" if loader == "forge" else loader), CONTROL)
    except OSError:
        print("this version has no control mod")
    prepare(loader, version)


def prepare(loader, version):
    """Downloads the game and what draws it on a virtual screen, because without a real OpenGL context most versions fail at the first block they draw."""
    if not shutil.which("xrandr"):
        subprocess.run(["sudo", "apt-get", "install", "-yq", "xvfb", "x11-xserver-utils", "xdotool", "imagemagick", "libgl1-mesa-dri", "libglx-mesa0", "libegl1", "libegl-mesa0", "libopenal1", "mesa-vulkan-drivers"], check=True, capture_output=True)
    once("version", "install", loader, version)
    # HMCL names accounts of other services like Microsoft's as well, upon which the game asks for a chat key.
    for path in glob.glob(f"{MINECRAFT}/versions/*/*.json"):
        with open(path) as f:
            text = f.read()
        if "${user_type}" in text:
            with open(path, "w") as f:
                f.write(text.replace("${user_type}", "msa"))
    once("launch", "--dry-run", "--headless", loader, version)


def controlled():
    return os.path.exists(CONTROL)


def alive():
    try:
        with open(f"{ROOT}/pid") as f:
            pid = int(f.read())
        os.kill(pid, 0)
        return pid
    except (OSError, ValueError):
        return 0


def leave():
    """Ends the client."""
    pid = alive()
    if not pid:
        return
    for sig in (signal.SIGTERM, signal.SIGKILL):
        os.killpg(pid, sig)
        for _ in range(20):
            if not alive():
                return
            time.sleep(0.5)


def spawn(loader, version, *more):
    leave()
    if not os.path.exists(INPUT):
        os.mkfifo(INPUT)
    agent = f"-Xms256M -Xmx{os.environ.get('LAB_HEAP', '2500M')} -javaagent:{PROCESS}={ACCOUNTS} -Dauthlibinjector.noLogFile"
    screen = str(100 + sum(NAME.encode()) % 300)  # clients that start together would pick the same free number
    # The parent forks and ends, so that the client outlives this command and is nobody's zombie.
    if os.fork():
        os.wait()
        return
    os.setsid()
    typing = os.open(INPUT, os.O_RDWR)
    with open(OUTPUT, "a") as out:
        command, options = headlessmc("launch", "--jvm", agent, *more, loader, version, stdin=typing, stdout=out, stderr=out)
        process = subprocess.Popen(["xvfb-run", "-n", screen, "-a", "-s", "-screen 0 854x480x24", *command], start_new_session=True, **options)
    with open(f"{ROOT}/pid", "w") as f:
        f.write(str(process.pid))
    os._exit(0)


def shown(since=0):
    with open(OUTPUT, errors="replace") as f:
        f.seek(since)
        return re.sub("§.|\x1b\\[[0-9;]*m", "", f.read())


def on_screen(*args):
    """Runs a program on the virtual screen of the client."""
    pid = subprocess.run(["pgrep", "-nf", PROCESS], text=True, capture_output=True).stdout.strip()
    try:
        with open(f"/proc/{pid}/environ") as f:
            env = dict(entry.split("=", 1) for entry in f.read().split("\0") if "=" in entry)
        subprocess.run(args, env=env, timeout=30)
    except (OSError, subprocess.TimeoutExpired) as err:
        print(f"{args[0]} failed:", err)


def picture(name):
    """Saves what the client draws."""
    on_screen("import", "-window", "root", f"{PICTURES}/{NAME}-{name}.png")


def types(text):
    """Enters a line into the chat with the keyboard of the virtual screen."""
    on_screen("xdotool", "mousemove", "427", "240", "key", "t", "sleep", "1", "type", "--delay", "60", text)
    on_screen("xdotool", "key", "Return")


def say(player, name, text):
    """The player says something in the game, and the server's log shows it as chat."""
    if controlled():
        ask(f"msg {text}")
    else:
        types(text)
    end = time.time() + 20
    while time.time() < end:
        if found := re.search(rf"^.*<[^>]*{player}> {re.escape(text)}$", software.read(name, "logs/latest.log").decode(errors="replace"), re.M):
            picture(f"chat-{int(time.time())}")
            return print(found[0])
        time.sleep(2)
    give_up(f"{name} logged no such message")


def give_up(why):
    """Ends this command after the client has written what each of its threads does."""
    picture(f"failed-{int(time.time())}")
    subprocess.run(["pkill", "-QUIT", "-f", rf"^\S*java .*{PROCESS}"])  # xvfb-run, whose arguments name it too, would end
    last = tail()
    time.sleep(3)
    sys.exit(f"{why}\n{last}")


def ask(*commands, wait=2.0):
    """Types commands into the running client and returns what it printed meanwhile."""
    since = os.path.getsize(OUTPUT)
    with open(INPUT, "w") as f:
        for command in commands:
            f.write(command + "\n")
    time.sleep(wait)
    return shown(since)


def tail(lines=40):
    text = "\n".join(line[:300] for line in shown().splitlines()[-lines:])
    return re.sub(r"(--accessToken,? )\S+", r"\1…", text)


def begin(loader, version, secs="420"):
    """Starts the client and waits for its main menu."""
    spawn(loader, version)
    start = time.time()
    while time.time() - start < float(secs):
        time.sleep(4)
        if not alive():
            sys.exit(f"the client ended\n{tail()}")
        screen = ask("gui", wait=3)
        if re.search(READY, screen):
            time.sleep(10)  # the menu is there before the game has loaded, which then opens it once more
            return print(f"in the main menu after {time.time() - start:.0f}s")
        if first := re.search(r"^(\d+) +Skip to Main Menu", screen, re.M):
            ask(f"click {first[1]}")
    sys.exit(f"no main menu\n{tail()}")


def join(loader, version, host):
    """Sends the client to the address, the way a player picks it in the server list."""
    if controlled():
        if not alive():
            begin(loader, version)
        for _ in range(3):
            ask("disconnect", wait=3)
            print(ask(f"connect {host} 25565", wait=5)[-600:])
            if "logging in too fast" not in seen():
                return
            log("the client is refused for logging in too fast and connects again")
        return
    if re.match(r"1\.1[45](\.|$)", version):  # started with an address, they enter before their textures are loaded and crash
        return picks(loader, version, host)
    spawn(loader, version, "--server", f"{host}:25565")
    print("started with the address")


def picks(loader, version, host):
    """Goes through Multiplayer and Direct Connect with the mouse."""
    leave()
    with open(f"{GAME}/options.txt", "a") as f:
        f.write(f"lastServer:{host}\n")
    since = os.path.getsize(OUTPUT) if os.path.exists(OUTPUT) else 0
    spawn(loader, version)
    end = time.time() + 180
    while "textures-atlas" not in (text := shown(since)) and "block-atlas" not in text and "blocks.png-atlas" not in text:
        if time.time() > end:
            sys.exit(f"the client does not finish loading\n{tail()}")
        time.sleep(2)
    time.sleep(10)
    warning = [("warning", 266, 292)] if version.startswith("1.15") else []
    for step, x, y in (("menu", 427, 284), *warning, ("servers", 427, 396), ("address", 427, 356)):
        picture(f"{version}-{step}")
        on_screen("xdotool", "mousemove", str(x), str(y), "sleep", "1", "click", "1")
        time.sleep(3)
    print("connects from the menu")


def seen():
    """What the client shows now."""
    if not alive():
        return "the client has ended"
    return ask("gui", "render 700", wait=3) if controlled() else tail(15)


def where(player, names):
    for name in names:
        if any(str(entry).endswith(player) for entry in software.online(name)):
            return name
    return ""


def inside(player, name, secs="240", stay="30", *others):
    """Waits until the server lists the player and then wants the player to stay."""
    start, last = time.time(), ""
    while where(player, [name]) != name:
        if time.time() - start > float(secs):
            give_up(f"{player} is not on {name} after {secs}s\n{seen()}\n---")
        if not alive():
            sys.exit(f"the client ended\n{tail()}")
        if controlled():
            screen = re.search(r"Screen: (\S+)", ask("gui", wait=1.5))
            if screen and screen[1] != last:
                last = screen[1]
                log("the client shows", last)
        time.sleep(1.5)
    print(f"on {name} after {time.time() - start:.0f}s")
    end, missed = time.time() + float(stay), 0
    while time.time() < end:
        time.sleep(3)
        missed = 0 if where(player, [name]) == name else missed + 1
        if missed == 2:
            sys.exit(f"{player} left {name} again\n{seen()}\n---\n{tail()}")
    print(f"still there after {stay}s")


def identity(player, name):
    """The server knows the player by the account's id where the panel promises that."""
    promised = software.status(name)["software"]["forwarding"]
    rows = [row for row in json.loads(software.read(name, "usercache.json")) if row["name"].endswith(player)]
    print(f"forwarding {promised}: {rows}")
    if not rows or (promised != "none") != (rows[0]["uuid"] != str(software.offline_id(rows[0]["name"]))):
        sys.exit(1)


def turned_away(want, secs="150"):
    """Waits until the client shows a text that matches."""
    end = time.time() + float(secs)
    while time.time() < end:
        text = seen()
        if re.search(want, text, re.S):
            return print(text)
        time.sleep(3)
    sys.exit(f"nothing on the screen matches {want!r}\n{seen()}\n---\n{tail()}")


def gate(version, host, stay="40"):
    """A client without mods is shown the code of the login space and stays there."""
    leave()
    prepare("vanilla", version)
    since, start = os.path.getsize(OUTPUT) if os.path.exists(OUTPUT) else 0, time.time()
    spawn("vanilla", version, "--server", f"{host}:25565")
    time.sleep(5)
    while not re.search(CODE, shown(since)):
        if time.time() - start > 240 or not alive():
            give_up(f"{version} shows no code after {time.time() - start:.0f}s")
        time.sleep(2)
    print(f"{version} shows the code after {time.time() - start:.0f}s")
    time.sleep(float(stay))
    if not alive():
        sys.exit(f"{version} ended\n{tail()}")
    picture(version)


def pump(source, target):
    try:
        while data := source.recv(65536):
            target.sendall(data)
    except OSError:
        pass
    for end in (source, target):
        end.close()


def passed_on(client, host, hold):
    time.sleep(hold)
    server = socket.create_connection((host, 25565))
    threading.Thread(target=pump, args=(server, client), daemon=True).start()
    pump(client, server)


def relay(host, hold="20"):
    """Passes connections on after a pause, because a client started with an address connects before it has loaded what it draws."""
    with socket.create_server(("127.0.0.2", 25565)) as entrance:
        while True:
            client = entrance.accept()[0]
            threading.Thread(target=passed_on, args=(client, host, float(hold)), daemon=True).start()


def link(player, code=""):
    """Takes the code that the client shows into the panel, as the Owner."""
    end = time.time() + 150
    while not code and time.time() < end:
        found = re.findall(CODE, seen() + shown())
        code = found[-1] if found else ""
        time.sleep(2)
    if not code:
        sys.exit(f"the client shows no code\n{seen()}\n---\n{tail()}")
    picture("code")
    print(software.must("POST", "/api/v1/account/link/verify", {"code": code}))


def entry(account_link, *changes):
    """Saves the entry policy with these fields changed, and waits until the proxy has read it."""
    url = "/api/v1/settings/entry-policy"
    now = software.must("GET", url)
    fields = ("useLobby", "mode", "defaultServer", "offlineAction", "waitingSpace", "fallbackServer", "revision")
    parse = {"true": True, "false": False}
    given = {k: parse.get(v, v) for k, v in (c.split("=", 1) for c in changes)}
    software.must("PUT", url, {**{k: now[k] for k in fields}, "requireAccountLink": account_link == "true", **given}, patience=120)
    time.sleep(20)
    print("saved")


def mark():
    """Notes how far the client has got, for hears, hears_nothing and code."""
    with open(f"{ROOT}/mark", "w") as f:
        f.write(str(os.path.getsize(OUTPUT)))


def chat():
    with open(f"{ROOT}/mark") as f:
        return [line for line in shown(int(f.read())).splitlines() if "[CHAT]" in line]


def hears(want, secs="25"):
    """Waits until the chat has a line since the mark that matches."""
    end = time.time() + float(secs)
    while time.time() < end:
        if line := next((line for line in chat() if re.search(want, line)), None):
            return print(line)
        time.sleep(1)
    sys.exit(f"no chat line matches {want!r}: {chat()[-12:]}\n{seen()}")


def hears_nothing(want):
    if lines := [line for line in chat() if re.search(want, line)]:
        sys.exit(f"the chat has {lines}")


def command(text):
    """A command of the player in the game, as soon as the client shows a world."""
    if not controlled():
        return print(types(f"/{text}"))
    end = time.time() + 30
    while "need to be ingame" in (said := ask(f"/{text}")) and time.time() < end:
        time.sleep(1)
    print(said)


def code(secs="60"):
    """Prints the newest code that the client has shown since the mark."""
    end = time.time() + float(secs)
    while time.time() < end:
        with open(f"{ROOT}/mark") as f:
            since = int(f.read())
        if found := re.findall(CODE, seen() + shown(since)):
            return print(found[-1])
        time.sleep(2)
    sys.exit(f"the client shows no code: {chat()[-12:]}\n{seen()}")


def looks():
    print(seen())


commands = {f.__name__: f for f in (mods, install, equip, begin, join, inside, say, identity, turned_away, gate, relay, link, leave, entry, command,
                                    mark, hears, hears_nothing, code, looks)}
if __name__ == "__main__":
    commands[sys.argv[1]](*sys.argv[2:])
