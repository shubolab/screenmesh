import Foundation
import AppKit
import SwiftUI

let blue = Color(red:0.16, green:0.48, blue:1)
let ink = Color(red:0.105, green:0.14, blue:0.21)
let slate = Color(red:0.38, green:0.43, blue:0.52)
let pale = Color(red:0.93,green:0.96,blue:1)
let line = Color(red:0.88,green:0.90,blue:0.93)
let emerald = Color(red:0.05,green:0.68,blue:0.44)

struct MacPeer:Identifiable {
    let id:String
    let name:String
    let chip:String
    let sharing:Bool
    let high:Bool
    let managed:Bool
    let stream:Bool
    let fresh:Bool
}
final class MeshModel:ObservableObject{
    @Published var server=UserDefaults.standard.string(forKey:"target") ?? "homelab"
    @Published var identity=UserDefaults.standard.string(forKey:"identity") ?? ""
    @Published var allow=UserDefaults.standard.object(forKey:"allow") as? Bool ?? true
    @Published var pop=false
    @Published var udp=false
    @Published var high=false
    @Published var leased=false
    static var supportsHigh:Bool {
        #if arch(arm64)
        if #available(macOS 14.0, *) {return true}
        #endif
        return false
    }
    @Published var running=false
    @Published var online=false
    @Published var ping=0
    @Published var issue=""
    @Published var sharing=false
    @Published var managed=false
    @Published var peers:[MacPeer]=[]
    @Published var current=""
    @Published var route=""
    @Published var url=""
    @Published var incoming=false
    var active:Process?
    var pipe:Pipe?
    let engine=Bundle.main.bundleURL.appendingPathComponent("Contents/Helpers/ScreenMeshEngine")
    let machine=Host.current().localizedName ?? "我的 Mac"
    static var chip:String {
        #if arch(arm64)
        return "Apple 芯片"
        #else
        return "Intel"
        #endif
    }
    func pickKey(){
        let p=NSOpenPanel()
        p.directoryURL=FileManager.default.homeDirectoryForCurrentUser.appendingPathComponent(".ssh")
        p.title="选择已获授权的 SSH 私钥"
        p.showsHiddenFiles=true
        guard p.runModal() == .OK,let u=p.url else{return}
        identity=u.path
    }
    func send(_ op:String,id:String=""){
        let msg:[String:Any]=["op":op,"id":id,"allow":allow]
        guard var d=try? JSONSerialization.data(withJSONObject:msg) else{return}
        d.append(10)
        try? pipe?.fileHandleForWriting.write(contentsOf:d)
    }
    func show(){
        if !url.isEmpty,let u=URL(string:"vnc://"+url){NSWorkspace.shared.open(u)}
    }
    func resetCall(){current="";route="";url="";incoming=false}
    func event(_ data:Data){
        guard let e=try? JSONSerialization.jsonObject(with:data) as? [String:Any],let k=e["event"] as? String else{return}
        let s=e["value"] as? String ?? ""
        switch k {
        case "online":
            guard let obj=e["value"] as? [String:Any] else{return}
            online=true;managed=obj["managed"] as? Bool ?? false;sharing=obj["sharing"] as? Bool ?? false
            ping=obj["delay"] as? Int ?? 0
            peers=(obj["devices"] as? [[String:Any]] ?? []).compactMap{d in
                guard let id=d["ID"] as? String,let name=d["Name"] as? String else{return nil}
                return MacPeer(id:id,name:name,chip:d["Chip"] as? String ?? "",sharing:d["Sharing"] as? Bool ?? false,high:d["High"] as? Bool ?? false,managed:d["Managed"] as? Bool ?? false,stream:d["Stream"] as? Bool ?? false,fresh:d["Fresh"] as? Bool ?? false)
            }.sorted{$0.name<$1.name}
            UserDefaults.standard.set(server,forKey:"target")
            UserDefaults.standard.set(identity,forKey:"identity")
        case "reconnect":online=false;resetCall();peers=[]
        case "error":issue=String(s.prefix(145))
        case "open":url=s;show()
        case "incoming":
            if !incoming || current != s {issue="";current=s;incoming=true;route="正在建立连接"}
        case "outgoing":current=peers.first{$0.id==s}?.name ?? "远程 Mac";incoming=false
        case "route":route=s
        case "lease":leased=e["value"] as? Bool ?? false
        case "ended":resetCall()
        default:break
        }
    }
    func start(){
        guard !running else{return}
        server=server.trimmingCharacters(in:.whitespacesAndNewlines)
        guard !server.isEmpty else{issue="请填写 SSH 地址";return}
        issue="";online=false;running=true
        let p=Process();active=p
        let input=Pipe();pipe=input;p.standardInput=input
        p.executableURL=engine;p.arguments=["join",server,machine,Self.chip,allow ? "yes":"no"]
        if !identity.isEmpty{
            var env=ProcessInfo.processInfo.environment;env["SCREENMESH_SSH_IDENTITY"]=identity;p.environment=env
        }
        let output=Pipe(),err=Pipe()
        p.standardOutput=output;p.standardError=err
        do{try p.run()}catch{issue="网络组件启动失败";leave();return}
        DispatchQueue.global().async{[weak self] in
            var buf=Data()
            while true{
                let d=output.fileHandleForReading.availableData
                if d.isEmpty{break};buf.append(d)
                while let idx=buf.firstIndex(of:10){
                    let record=Data(buf[..<idx]);buf.removeSubrange(...idx)
                    DispatchQueue.main.async{[weak self] in
                        guard let self=self,self.active===p else{return};self.event(record)
                    }
                }
            }
        }
        DispatchQueue.global().async{[weak self] in
            var msg=Data()
            while true{
                let d=err.fileHandleForReading.availableData
                if d.isEmpty{break};msg.append(d);msg=Data(msg.suffix(2000))
            }
            let log=String(decoding:msg,as:UTF8.self)
            DispatchQueue.main.async{[weak self] in
                guard let self=self,self.active===p else{return}
                if log.contains("Permission denied"){self.issue="SSH 认证失败，请检查账户，或在右上角选择 SSH 私钥。"}
                else if log.contains("Host key verification"){self.issue="主机指纹未通过校验，请先确认 SSH 主机身份。"}
                else if self.issue.isEmpty{self.issue="无法连接，请检查 SSH 地址及 Linux 账户权限。"}
                self.leave()
            }
        }
    }
    func leave(){
        active=nil
        try? pipe?.fileHandleForWriting.close()
        pipe=nil;leased=false;running=false;online=false;ping=0;peers=[];sharing=false;resetCall()
    }
    func shutdown(){leave()}
}

struct Diagram:View{
    var body:some View{
        ZStack{
            ForEach(0..<3){n in
                Circle().stroke(Color.white.opacity(0.105),lineWidth:1.3)
                    .frame(width:CGFloat(134+n*63),height:CGFloat(134+n*63))
            }
            HStack(spacing:9){
                Image(systemName:"desktopcomputer").font(.system(size:42,weight:.medium))
                ForEach(0..<3){_ in Circle().frame(width:4,height:4).opacity(0.8)}
                Image(systemName:"arrow.left.arrow.right").font(.system(size:19,weight:.bold))
                    .frame(width:43,height:43).background(.white.opacity(0.18)).clipShape(Circle())
                ForEach(0..<3){_ in Circle().frame(width:4,height:4).opacity(0.8)}
                Image(systemName:"laptopcomputer").font(.system(size:42,weight:.medium))
            }.foregroundColor(.white.opacity(0.85))
        }.frame(width:280,height:140)
    }
}
struct Panel:View{
    @ObservedObject var m:MeshModel
    private let version = (Bundle.main.infoDictionary?["ScreenMeshVersion"] as? String)
        ?? (Bundle.main.infoDictionary?["CFBundleShortVersionString"] as? String) ?? ""
    init(model:MeshModel){m=model}
    var titleBar:some View{
        HStack(spacing:9){
            Text("ScreenMesh").font(.system(size:16,weight:.bold))
            Text(version).font(.system(size:11,weight:.medium)).foregroundColor(slate)
            Spacer()
            Circle().fill(m.online ? emerald:m.running ? .orange:Color.gray.opacity(0.6)).frame(width:8,height:8)
            Text(m.online ? "中转机在线   \(m.ping) ms" : m.running ? "正在连接":"未连接").font(.system(size:13)).foregroundColor(slate)
            Divider().frame(height:14).padding(.horizontal,6)
            Button{m.pop.toggle()}label:{Image(systemName:"slider.horizontal.3").font(.system(size:16,weight:.medium)).frame(width:26,height:28)}.help("SSH 连接设置")
            .popover(isPresented:$m.pop,arrowEdge:.bottom){
                VStack(alignment:.leading,spacing:14){
                    Text("SSH 登录设置").font(.headline)
                    Text("支持 SSH 别名或 用户@主机:端口。默认 homelab，优先读取本机 SSH 配置。").font(.system(size:13)).foregroundColor(slate)
                    Text("user@relay.example.com:2222").textSelection(.enabled).font(.system(.body,design:.monospaced))
                    Divider()
                    Text(m.identity.isEmpty ? "认证方式   系统 SSH 配置" : URL(fileURLWithPath:m.identity).lastPathComponent)
                    HStack{
                        Button("选择私钥"){m.pop=false;m.pickKey()}
                        Button("使用默认配置"){m.identity=""}
                    }.buttonStyle(.bordered).disabled(m.running)
                    Text("私钥留在本机。首次连接请核对服务器指纹。").font(.caption).foregroundColor(slate)
                }.padding(22).frame(width:320)
            }
        }.padding(.leading,86).padding(.trailing,22).frame(height:54)
    }
    var banner:some View{
        ZStack(alignment:.trailing){
            LinearGradient(colors:[Color(red:0.12,green:0.44,blue:1),Color(red:0.32,green:0.62,blue:1)],startPoint:.leading,endPoint:.trailing)
            Diagram().padding(.trailing,30)
            VStack(alignment:.leading,spacing:15){
                Text(m.online ? "已连接中转机" : "连接 SSH 中转机").font(.system(size:23,weight:.bold)).foregroundColor(.white)
                HStack(spacing:12){
                    HStack(spacing:10){
                        Image(systemName:"terminal").foregroundColor(slate)
                        TextField("SSH 别名或 用户@主机:端口",text:$m.server).textFieldStyle(.plain).font(.system(size:15,weight:.medium))
                         .disabled(m.running).onSubmit{m.start()}
                    }.padding(.horizontal,15).frame(width:358,height:43).background(Color.white).cornerRadius(9)
                    Button{if m.running{m.leave()}else{m.start()}}label:{
                        Text(m.online ? "断开连接":m.running ? "取消":"连接").font(.system(size:15,weight:.semibold))
                            .foregroundColor(.white).frame(width:105,height:43).background(Color(red:0.07,green:0.28,blue:0.75).opacity(0.84)).cornerRadius(9)
                    }
                }
            }.frame(maxWidth:.infinity,alignment:.leading).padding(.leading,37)
        }.frame(height:148).clipped().cornerRadius(9).padding(.horizontal,8)
    }
    func settings(){NSWorkspace.shared.open(URL(string:"x-apple.systempreferences:com.apple.Sharing-Settings.extension")!)}
    var local:some View{
        HStack(spacing:14){
            Image(systemName:"apple.logo").font(.system(size:23)).foregroundColor(.white).frame(width:44,height:44).background(blue).cornerRadius(11)
            VStack(alignment:.leading,spacing:6){
                HStack{Text(m.machine).font(.system(size:15,weight:.semibold)).lineLimit(1)
                    Text("本机").font(.system(size:11)).foregroundColor(blue).padding(.horizontal,6).padding(.vertical,2).background(pale).cornerRadius(4)}
                HStack(spacing:9){
                    Text(MeshModel.chip)
                    Text("·")
                    if m.online && m.sharing{Text(m.allow ? (m.managed ? "远程管理已开启":"屏幕共享服务在线"):"被控已暂停")}
                    else{Button("系统屏幕共享设置 ↗"){settings()}.foregroundColor(blue)}
                }.font(.system(size:12)).foregroundColor(slate)
            }
            Spacer()
            Toggle("允许本机被控",isOn:$m.allow).toggleStyle(.switch).tint(blue).font(.system(size:13)).onChange(of:m.allow){ value in
                UserDefaults.standard.set(value,forKey:"allow");m.send("allow")
            }
        }.padding(.horizontal,20).frame(height:82).background(Color(red:0.976,green:0.982,blue:0.99)).cornerRadius(11)
        .overlay(RoundedRectangle(cornerRadius:11).stroke(line,lineWidth:1))
    }
    var heading:some View{
        HStack(spacing:9){
            Text("在线设备").font(.system(size:17,weight:.semibold))
            Text(String(m.peers.count)).font(.system(size:12,weight:.medium)).padding(.horizontal,7).padding(.vertical,2).foregroundColor(slate).background(line.opacity(0.6)).cornerRadius(6)
            Button{m.send("refresh")}label:{Image(systemName:"arrow.clockwise").foregroundColor(slate).frame(width:26,height:26)}.help("刷新设备和本机共享状态").disabled(!m.online)
            Spacer()
            if m.udp && MeshModel.supportsHigh {
                Toggle("苹果高性能（实验性）",isOn:$m.high).toggleStyle(.checkbox).tint(blue)
                    .font(.system(size:13)).foregroundColor(slate).disabled(!m.current.isEmpty)
                    .help("首次使用需双方授权临时网卡。退出或断开中转机后授权结束。")
                    .padding(.trailing,6)
            }
            HStack(spacing:3){
                ForEach([false,true],id:\.self){u in
                    Button{m.udp=u;m.issue=""}label:{
                        Text(u ? "UDP 转发":"兼容转发").font(.system(size:13,weight:.medium)).frame(width:90,height:29)
                        .foregroundColor(m.udp==u ? blue:slate).background(m.udp==u ? Color.white:Color.clear).cornerRadius(7)
                        .contentShape(Rectangle())
                    }
                }
            }.padding(3).background(Color(red:0.936,green:0.947,blue:0.966)).cornerRadius(9).disabled(!m.current.isEmpty)
        }
    }
    var empty:some View{
        VStack(spacing:11){
            Image(systemName:"desktopcomputer.and.macbook").font(.system(size:42,weight:.regular)).foregroundColor(blue.opacity(0.55)).padding(.bottom,4)
            Text(m.online ? "等待其他 Mac 上线" : m.running ? "正在通过 SSH 连接":"尚未连接中转机").font(.system(size:16,weight:.semibold))
            Text(m.online ? "在另一台 Mac 上连接同一个 Linux 账户，设备会自动出现在这里。" : "两台 Mac 使用同一个 Linux 账户，即可互相发现。")
              .font(.system(size:13)).foregroundColor(slate)
        }.frame(maxWidth:.infinity,maxHeight:.infinity)
    }
    func row(_ device:MacPeer)->some View{
        HStack(spacing:14){
            Image(systemName:"desktopcomputer").font(.system(size:21)).foregroundColor(blue).frame(width:44,height:44).background(pale).cornerRadius(10)
            VStack(alignment:.leading,spacing:6){
                Text(device.name).font(.system(size:15,weight:.semibold)).lineLimit(1)
                HStack(spacing:6){
                    Circle().fill(device.sharing ? emerald:.orange).frame(width:7,height:7)
                    Text(device.sharing ? (device.managed ? "远程管理 · 请确认权限" : "共享服务在线") : "未允许被控")
                    Text("·  "+device.chip)
                    Text("·  "+String(device.id.suffix(5)).uppercased())
                }.font(.system(size:12)).foregroundColor(slate)
            }
            Spacer()
            Button{
                if m.udp && !device.stream {
                    m.issue="对方是旧版 ScreenMesh。请将两端都更新至 0.4 或更新版本，或使用兼容转发。"
                    return
                }
                if m.udp && m.high && !device.fresh {
                    m.issue="避免旧视频占用下一次连接，请先将另一台 Mac 的 ScreenMesh 更新到 0.4.1。"
                    return
                }
                if m.udp && m.high && !device.high {
                    m.issue="这台设备不支持苹果高性能模式，请取消勾选后使用标准屏幕共享。"
                    return
                }
                m.issue=""
                m.send(m.udp ? (m.high ? "udp":"stream"):"tcp",id:device.id)
            }label:{
                Text("远程控制").font(.system(size:14,weight:.semibold)).foregroundColor(.white).frame(width:108,height:36)
                    .background(device.sharing ? blue:slate.opacity(0.38)).cornerRadius(8)
            }.disabled(!device.sharing || !m.current.isEmpty)
        }.padding(.horizontal,18).frame(height:77).background(Color.white).cornerRadius(10).overlay(RoundedRectangle(cornerRadius:10).stroke(line))
    }
    var active:some View{
        HStack(spacing:12){
            Image(systemName:"arrow.left.arrow.right").foregroundColor(blue)
            VStack(alignment:.leading,spacing:6){
                Text((m.incoming ? "来自 " : "连接到 ")+m.current).font(.headline).lineLimit(1)
                Text(m.route).foregroundColor(slate).font(.caption)
            }
            Spacer()
            if !m.url.isEmpty{Button("打开屏幕共享"){m.show()}.foregroundColor(blue)}
            Button("停止转发"){m.send("stop")}.foregroundColor(.red).padding(.horizontal,10)
        }.padding(15).background(pale).cornerRadius(10)
    }
    var footer:some View{
        HStack(spacing:9){
            Image(systemName:m.issue.isEmpty ? "info.circle":"exclamationmark.triangle")
            if !m.issue.isEmpty {Text(m.issue).lineLimit(2).help(m.issue);Spacer();Button("关闭"){m.issue=""}}
            else if m.online && m.leased && m.current.isEmpty {
                Text("临时网卡已关闭。同一方向重连可复用授权，空闲 10 分钟后自动结束。")
                Spacer();Button("结束授权"){m.send("release")}.foregroundColor(blue)
            }
            else if m.online && !m.current.isEmpty && m.route.contains("SSH 备用"){
                Text("部分流量正在走 SSH。若画面卡顿，请使用单屏、较低的实际分辨率，或切换至标准模式。")
                Spacer()
            }
            else if m.udp && m.high && m.current.isEmpty {
                Text("首次连接需双方授权临时网卡。同方向重连可复用授权，空闲 10 分钟后自动结束。")
                Spacer()
            }
            else if m.online && m.managed && m.allow && (m.current.isEmpty || m.incoming) {
                Text("本机由「远程管理」接管。请给登录用户授予「观察」和「控制」权限，或改用「屏幕共享」。")
                Spacer();Button("打开设置"){settings()}.foregroundColor(blue)
            }
            else if m.online && !m.sharing && m.allow{
                Text("本机尚未开启屏幕共享。开启后点击设备列表的刷新按钮。");Spacer();Button("打开设置"){settings()}.foregroundColor(blue)
            }else{
                if m.udp && m.high {
                    Text("需两台 Apple 芯片 Mac 搭载 macOS 14 或更高版本。双方授权临时网卡后，在屏幕共享中选「高性能」。")
                } else if m.udp {
                    Text("屏幕共享请选择「标准」。优先使用加密 UDP，网络受限时自动切换到 SSH。")
                } else {
                    Text("兼容模式请选择「标准」。登录时使用被控 Mac 的账户和密码。")
                }
                Spacer()
            }
        }.font(.system(size:13)).foregroundColor(m.issue.isEmpty ? slate:.red).frame(height:54)
    }
    var body:some View{
        VStack(spacing:0){
            titleBar
            banner
            VStack(alignment:.leading,spacing:0){
                local.padding(.top,25)
                heading.padding(.top,23).padding(.bottom,13)
                if !m.current.isEmpty{active.padding(.bottom,9)}
                if m.peers.isEmpty{empty}
                else{ScrollView{LazyVStack(spacing:10){ForEach(m.peers){device in row(device)}}.padding(1)}}
                Rectangle().fill(line).frame(height:1)
                footer
            }.padding(.horizontal,44)
        }.buttonStyle(.plain).frame(width:920,height:668).foregroundColor(ink).background(Color.white).preferredColorScheme(.light).ignoresSafeArea()
    }
}
@main
final class App: NSObject, NSApplicationDelegate, NSWindowDelegate{
    var window:NSWindow!
    let model=MeshModel()
    static func main(){
        let app=NSApplication.shared
        let d=App();app.delegate=d;app.setActivationPolicy(.regular)
        withExtendedLifetime(d){app.run()}
    }
    func applicationDidFinishLaunching(_ note:Notification){
        let menu=NSMenu();let root=NSMenuItem();menu.addItem(root);let sub=NSMenu()
        sub.addItem(withTitle:"退出 ScreenMesh",action:#selector(NSApplication.terminate(_:)),keyEquivalent:"q");root.submenu=sub;NSApp.mainMenu=menu
        let editRoot=NSMenuItem();menu.addItem(editRoot)
        let edit=NSMenu(title:"编辑")
        edit.addItem(withTitle:"撤销",action:Selector(("undo:")),keyEquivalent:"z")
        edit.addItem(withTitle:"剪切",action:#selector(NSText.cut(_:)),keyEquivalent:"x")
        edit.addItem(withTitle:"拷贝",action:#selector(NSText.copy(_:)),keyEquivalent:"c")
        edit.addItem(withTitle:"粘贴",action:#selector(NSText.paste(_:)),keyEquivalent:"v")
        edit.addItem(withTitle:"全选",action:#selector(NSText.selectAll(_:)),keyEquivalent:"a")
        editRoot.submenu=edit
        let view=NSHostingView(rootView:Panel(model:model))
        window=NSWindow(contentRect:NSRect(x:0,y:0,width:920,height:668),styleMask:[.titled,.closable,.miniaturizable,.fullSizeContentView],backing:.buffered,defer:false)
        window.title="ScreenMesh";window.titleVisibility = .hidden;window.titlebarAppearsTransparent=true;window.isMovableByWindowBackground=true
        window.isReleasedWhenClosed=false;window.delegate=self
        window.contentView=view;window.center();window.makeKeyAndOrderFront(nil);NSApp.activate(ignoringOtherApps:true)
        // Join only when requested.
        #if PREVIEW
        if let path=ProcessInfo.processInfo.environment["SCREENMESH_PREVIEW"]{
            DispatchQueue.main.asyncAfter(deadline:.now()+2){
                view.layoutSubtreeIfNeeded()
                if let image=view.bitmapImageRepForCachingDisplay(in:view.bounds){
                    view.cacheDisplay(in:view.bounds,to:image)
                    try? image.representation(using:.png,properties:[:])?.write(to:URL(fileURLWithPath:path))
                }
                NSApp.terminate(nil)
            }
        }
        #endif
    }
    func applicationDidBecomeActive(_ notification:Notification){
        if model.online && model.current.isEmpty && model.allow && !model.sharing { model.send("refresh") }
    }
    func applicationShouldTerminateAfterLastWindowClosed(_ sender:NSApplication)->Bool{true}
    func applicationWillTerminate(_ notification:Notification){model.shutdown()}
}
