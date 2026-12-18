import assert from 'node:assert/strict'
import { chromium } from 'playwright-core'
const browser = await chromium.launch({executablePath:process.env.SCREENMESH_CHROME})
const [url,ws] = process.argv.slice(2)
const macID='a'.repeat(20),winID='b'.repeat(20)
const macConfig={name:'Studio',chip:'Apple 芯片',high:true,version:'0.5.0',allow:true,startup:{enabled:false}}
const devices=[
  {ID:macID,Platform:'darwin',Name:'Mac mini',Chip:'Apple 芯片',Sharing:true,High:true,Fresh:true,Stream:true},
  {ID:winID,Platform:'windows',Name:'Studio PC',Chip:'x64',Sharing:true},
  {ID:'c'.repeat(20),Name:'Work MacBook',Chip:'Intel',Sharing:false},
]
const online={delay:21,sharing:true,devices}
try {
  for (const mac of [true,false]) {
    const p = await browser.newPage({viewport:{width:900,height:660}})
    p.setDefaultTimeout(5500)
    const errors = []
    p.on('pageerror',e=>{errors.push(e);console.error(e)})
    p.on('console',m=>{if(m.type()==='error') console.error(m.text())})
    if (mac) await p.addInitScript(()=>{
      window.commands=[]
      window.webkit={messageHandlers:{mesh:{postMessage:c=>window.commands.push(c)}}}
    })
    await p.goto(url)
    await p.waitForFunction(()=>typeof window.startViewer==='function')
    const recv=(event,value)=>p.evaluate(m=>window.receive(m),{event,value})
    if (mac) {
      await recv('config',macConfig)
    } else {
      await p.waitForFunction(()=>document.getElementById('machine').textContent==='Test Windows')
    }
    assert.equal(await p.locator('#modes').isVisible(),mac)
    assert.match(await p.textContent('#serverHint'),/无需输入 ssh/)
    assert(await p.isDisabled('#autoConnect'))
    for (const bad of ['', 'home:0', 'host:65536', 'ssh -p 22 home:33','ssh -i secret home','ssh home uname','-oProxyCommand=a','a;echo']) {
      await p.fill('#server',bad)
      await p.press('#server','Enter')
      assert.equal(await p.getAttribute('#server','aria-invalid'),'true',bad)
      assert(await p.isEditable('#server'))
    }
    if (mac) {
      const inputs = ['homelab',' ssh home ', 'ssh://dev@host:22', 'ssh -p2222 dev@host','ssh dev@host -p 2200']
      assert.deepEqual(await p.evaluate(xs=>xs.map(relayAddress),inputs),['homelab','home','dev@host:22','dev@host:2222','dev@host:2200'])
      assert.deepEqual(await p.evaluate(()=>window.commands),[{op:'ready'}])
    }
    await p.fill('#server','ssh -p 2222 demo@relay.example.com')
    await p.click('#join')
    assert.equal(await p.inputValue('#server'),'demo@relay.example.com:2222')
    await recv('online',online)
    assert.equal(await p.locator('article').count(),3)
    assert(await p.locator('article').last().getByRole('button').isDisabled())
    if(mac && process.env.SCREENMESH_SCREENSHOT) await p.screenshot({path:process.env.SCREENMESH_SCREENSHOT,animations:'disabled'})
    await p.click('#settings')
    assert.equal(await p.isVisible('#standardSettings'),mac)
    assert(await p.isEnabled('#autoConnect'))
    assert(await p.isDisabled('#pick'))
    await recv('startup',{enabled:false})
    await p.check('#startup')
    await recv('startup',{enabled:false,message:'请允许启动',needsApproval:true})
    assert.equal(await p.isChecked('#startup'),false)
    assert(await p.isVisible('#startupSettings'))
    assert.match(await p.textContent('#startupHint'),/请允许启动/)
    if(mac) {
      await p.click('#removeStartup')
      assert.deepEqual(await p.evaluate(()=>window.commands.at(-1)),{op:'startup',enabled:false})
      await recv('startup',{enabled:false})
      await p.check('#startup')
    }
    await recv('startup',{enabled:true})
    assert(await p.isChecked('#startup'))
    assert(await p.isHidden('#startupSettings'))
    assert.match(await p.textContent('#startupHint'),mac ? /菜单栏/ : /系统托盘/)
    await p.check('#autoConnect')
    await recv('autoConnect',true)
    assert(await p.isHidden('#newVersion'))
    await p.click('#checkUpdate')
    assert(await p.isDisabled('#checkUpdate'))
    await recv('update',{state:'error',message:'无法连接 GitHub'})
    assert.match(await p.textContent('#updateStatus'),/无法连接 GitHub/)
    assert(await p.isEnabled('#checkUpdate'))
    assert.equal(await p.textContent('#title'),'已连接中转机')
    await recv('update',{state:'current'})
    assert.match(await p.textContent('#updateStatus'),/未发现新版本/)
    assert(await p.isHidden('#viewRelease'))
    await recv('update',{state:'available',version:'0.5.1'})
    assert.match(await p.textContent('#updateStatus'),/0\.5\.1/)
    await p.click('#viewRelease')
    await p.click('#closeKeys')
    assert.match(await p.textContent('#newVersion'),/0\.5\.1/)
    if(mac) {
      const last = () => p.evaluate(()=>window.commands.at(-1))
      assert.deepEqual(await p.evaluate(()=>window.commands.slice(-3)),[{op:'autoConnect',enabled:true},{op:'checkUpdate'},{op:'openRelease'}])
      await p.click('#newVersion')
      assert.deepEqual(await last(),{op:'openRelease'})
      await recv('showSettings',true)
      assert(await p.isVisible('#keys'))
      await p.click('#closeKeys')
      assert.equal(await p.locator('#mode option').count(),2)
      const connectMac = () => p.locator('article').first().getByRole('button').click()
      await connectMac()
      assert.deepEqual(await last(),{op:'stream',id:macID})
      await recv('ended',true)
      await recv('online',{...online,devices:[{ID:macID,Name:'Older Mac',Sharing:true}]})
      await connectMac()
      assert.deepEqual(await last(),{op:'tcp',id:macID})
      await recv('ended',true)
      await p.selectOption('#mode','udp')
      assert(await p.locator('article button').isDisabled())
      await p.selectOption('#mode','standard')
      await recv('online',online)
      await p.click('#settings')
      await p.check('#sshOnly')
      await p.click('#closeKeys')
      await connectMac()
      assert.deepEqual(await last(),{op:'tcp',id:macID})
      await recv('ended',true)
      await p.selectOption('#mode','udp')
    }
    await p.getByText('连接 RDP',{exact:true}).click()
    await recv('outgoing',winID)
    await recv('openRDP','127.0.0.1:50001')
    assert.equal(await p.locator('#reopen').textContent(),'打开远程桌面')
    await recv('ended',true)
    await p.locator('article').first().getByRole('button').click()
    await recv('outgoing',macID)
    if(mac) {
      assert.deepEqual(await p.evaluate(()=>window.commands.slice(-2)),[{op:'rdp',id:winID},{op:'udp',id:macID}])
      await recv('reconnect',{attempt:2,delay:6})
      assert(await p.isHidden('#call'))
      assert.equal(await p.locator('article').count(),0)
      assert.match(await p.textContent('#serverHint'),/第 2 次重连/)
      assert.equal(await p.textContent('#join'),'取消重连')
      assert(!(await p.isEditable('#server')))
      await recv('online',online)
      assert.equal(await p.locator('article').count(),3)
      assert.equal(await p.textContent('#join'),'断开')
      await recv('reconnect',{attempt:1,delay:3})
      await p.click('#join')
      assert.deepEqual(await p.evaluate(()=>window.commands.at(-1)),{op:'leave'})
      await recv('left',true)
      assert(await p.isEditable('#server'))

      await p.reload()
      const cfg={...macConfig,allow:false,high:false,autoConnect:true,target:'home'}
      await recv('config',cfg)
      assert(await p.isHidden('#modes'))
      assert.deepEqual(await p.evaluate(()=>window.commands.at(-1)),{op:'join',target:'home',allow:false,automatic:true})
      await recv('left',true)
      await recv('config',cfg)
      assert.equal(await p.evaluate(()=>window.commands.filter(c=>c.op==='join').length),1)
      await p.reload()
      await recv('config',{...cfg,initial:false})
      assert.deepEqual(await p.evaluate(()=>window.commands),[{op:'ready'}])
      await p.fill('#server','ssh home')
      await p.press('#server','Enter')
      assert.deepEqual(await p.evaluate(()=>window.commands.at(-1)),{op:'join',target:'home',allow:false,automatic:false})
    } else {
      await recv('viewer',ws)
      await p.waitForSelector('#credentials[open]')
      console.log('Viewer reached Mac credentials dialog. Username field visible:',await p.locator('#username').isVisible())
      await p.click('#cancelLogin')
      await p.evaluate(()=>queue)
    }
    assert.deepEqual(errors,[])
    await p.close()
  }
} finally {await browser.close()}
