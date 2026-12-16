"""Uses two launches of the shipped Mac engine and the real system RFB greeting."""
import sys, json, socket, select, time, pathlib, contextlib, subprocess
engine=pathlib.Path(sys.argv[1]).resolve()
server=sys.argv[2] if len(sys.argv)>2 else "homelab"
with contextlib.ExitStack() as stack:
    def start(name,server):
        p=subprocess.Popen([engine,"join",server,name,"test","yes"],stdin=subprocess.PIPE,stdout=subprocess.PIPE,text=True)
        def stop():
            if not p.stdin.closed:p.stdin.close()
            p.wait(timeout=12)
        stack.callback(stop)
        return p
    def send(p,op,**kwargs):
        p.stdin.write(json.dumps(dict(op=op,**kwargs))+"\n");p.stdin.flush()
    def wait(p,kind,match=lambda value: True):
        end=time.monotonic()+65
        while time.monotonic()<end:
            if not select.select([p.stdout],[],[],.2)[0]:continue
            l=p.stdout.readline()
            if not l:raise RuntimeError("process closed")
            m=json.loads(l)
            if m["event"]=="error":raise RuntimeError(m["value"])
            if m["event"]==kind and match(m["value"]):return m["value"]
        raise RuntimeError("timeout "+kind)
    def find(p,name,sharing=True):
        def pick(v):return [x for x in v["devices"] if x["Name"]==name and x["Sharing"]==sharing]
        value=wait(p,'online',pick)
        print(name,"visible",value["delay"],"ms, sharing",sharing,flush=True)
        return pick(value)[0]["ID"]
    a=start("ScreenMesh-check-A",server)
    wait(a,"online")
    b=start("ScreenMesh-check-B",sys.argv[3] if len(sys.argv)>3 else server)
    aid=find(b,"ScreenMesh-check-A");bid=find(a,"ScreenMesh-check-B")
    for v,h,ident in [(a,b,bid),(b,a,aid)]:
        send(v,'tcp',id=ident)
        addr=wait(v,'open')
        with socket.create_connection(('127.0.0.1',int(addr.split(':')[-1])),7) as c:
            header=c.recv(12)
            print("real service",header,flush=True)
            assert header.startswith(b"RFB 003.")
        send(v,'stop')
        wait(v,'ended');wait(h,'ended')
    send(a,'allow',allow=False)
    find(b,'ScreenMesh-check-A',False)
    a.stdin.close();a.wait(timeout=10)
    wait(b,'online',lambda v:not any(d["ID"]==aid for d in v["devices"]))
    print('offline removed',flush=True)
