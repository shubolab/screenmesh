"""Real SSH + two instances of the shipped engine. Read the RFB banner only."""
import contextlib
import json
import os
import pathlib
import queue
import secrets
import socket
import subprocess
import sys
import threading
import time

engine = pathlib.Path(sys.argv[1]).resolve()
server = sys.argv[2] if len(sys.argv)>2 else os.environ["SCREENMESH_SSH"]
other = sys.argv[3] if len(sys.argv)>3 else server
native = os.getenv("SCREENMESH_DIRECT") == "1"


class Mac:
    def __init__(self, stack, name, address):
        self.name = name
        self.proc = subprocess.Popen([engine, "join", address, name, "test", "yes"],
                                     stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True)
        stack.callback(self.stop)
        self.queue = queue.Queue()
        self.pending = []
        threading.Thread(target=self.read, daemon=True).start()

    def read(self):
        for line in self.proc.stdout:
            self.queue.put(json.loads(line))
        self.queue.put(None)

    def stop(self):
        if not self.proc.stdin.closed:
            self.proc.stdin.close()
        self.proc.wait(timeout=12)

    def send(self, op, **kwargs):
        self.proc.stdin.write(json.dumps(dict(op=op, **kwargs))+"\n")
        self.proc.stdin.flush()

    def wait(self, kind, match=lambda value: True, timeout=22):
        end = time.monotonic()+timeout
        while True:
            for i, msg in enumerate(self.pending):
                if msg["event"] == kind and match(msg["value"]):
                    return self.pending.pop(i)["value"]
            try:
                msg = self.queue.get(timeout=max(0,end-time.monotonic()))
            except queue.Empty:
                raise RuntimeError(self.name+" timeout "+kind) from None
            if msg is None:
                raise RuntimeError(self.name+" exited")
            event = msg["event"]
            if event == "error":
                raise RuntimeError(self.name+" "+msg["value"])
            if event == "route":
                print(self.name, msg["value"], flush=True)
            if event in ("online", "route"):
                self.pending = [m for m in self.pending if m["event"] != event]
            self.pending.append(msg)

    def find(self, peer, sharing=True):
        def pick(v):
            return [d for d in v["devices"] if d["Name"]==peer.name and d["Sharing"]==sharing]
        value = self.wait("online", pick)
        print(self.name, "found", peer.name, value["delay"], "ms, sharing", sharing, flush=True)
        return pick(value)[0]["ID"]


with contextlib.ExitStack() as stack:
    token = secrets.token_hex(3)
    a = Mac(stack, "ScreenMesh-A-"+token, server)
    a.wait("online",timeout=65)
    b = Mac(stack, "ScreenMesh-B-"+token, other)
    b.wait("online",timeout=65)
    aid, bid = b.find(a), a.find(b)
    for mode in ("tcp", "stream"):
        for viewer, host, ident in [(a, b, bid), (b, a, aid)]:
            viewer.send(mode, id=ident)
            addr = viewer.wait("open")
            ip, port = addr.split(":")
            assert ip=="127.0.0.1"
            with socket.create_connection((ip, int(port)), 12) as conn:
                header = conn.makefile("rb").read(12)
                print(mode, viewer.name, "received", header, flush=True)
                assert header.startswith(b"RFB 003.")
                # A previous authentication dialog may still hold its TCP connection.
                with socket.create_connection((ip, int(port)), 10) as retry:
                    assert retry.makefile("rb").read(12) == header
                    print("overlapping retry returned RFB", mode, flush=True)
            viewer.send("stop")
            for peer in (viewer, host):
                peer.wait("ended")
                if mode=="stream":
                    counts = peer.wait("traffic")
                    print(peer.name, counts, flush=True)
                    if native:
                        assert counts["udpTx"] and counts["udpRx"], counts
                        assert not counts["sshTx"] and not counts["sshRx"], counts
    a.send("allow", allow=False)
    b.find(a, False)
    b.send("stream",id=aid)
    try:
        b.wait("open")
    except RuntimeError as err:
        if "未开启" not in str(err):
            raise
        print("disabled host rejected new connection", flush=True)
    else:
        raise AssertionError("unexpectedly connected to disabled host")
    b.wait("ended")
    a.stop()
    b.wait("online", lambda v:not any(d["ID"]==aid for d in v["devices"]))
    print("offline removed", flush=True)
