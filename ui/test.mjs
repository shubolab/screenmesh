import assert from 'node:assert/strict'
import { chromium } from 'playwright-core'
const browser = await chromium.launch({executablePath:process.env.SCREENMESH_CHROME})
const [url,ws] = process.argv.slice(2)
const macID='a'.repeat(20),winID='b'.repeat(20)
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
      await recv('config',{name:'Studio',chip:'Apple 芯片',high:true,version:'0.5.0',allow:true})
    } else {
      await p.waitForFunction(()=>document.getElementById('machine').textContent==='Test Windows')
    }
    assert.equal(await p.locator('#modes').isVisible(),mac)
    await p.fill('#server','demo@relay.example.com')
    await p.click('#join')
    await recv('online',{delay:21,sharing:true,devices:[
      {ID:macID,Platform:'darwin',Name:'Mac mini',Chip:'Apple 芯片',Sharing:true,High:true,Fresh:true,Stream:true},
      {ID:winID,Platform:'windows',Name:'Studio PC',Chip:'x64',Sharing:true},
      {ID:'c'.repeat(20),Name:'Work MacBook',Chip:'Intel',Sharing:false},
    ]})
    assert.equal(await p.locator('article').count(),3)
    assert(await p.locator('article').last().getByRole('button').isDisabled())
    if(mac && process.env.SCREENMESH_SCREENSHOT) await p.screenshot({path:process.env.SCREENMESH_SCREENSHOT})
    if(mac) await p.selectOption('#mode','udp')
    await p.getByText('连接 RDP',{exact:true}).click()
    await recv('outgoing',winID)
    await recv('openRDP','127.0.0.1:50001')
    assert.equal(await p.locator('#reopen').textContent(),'打开远程桌面')
    await recv('ended',true)
    await p.locator('article').first().getByRole('button').click()
    await recv('outgoing',macID)
    if(mac) {
      assert.deepEqual(await p.evaluate(()=>window.commands.map(c=>c.op)),['ready','join','rdp','udp'])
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
