import AppKit
let dir=CommandLine.arguments[1]
for n in [16,32,128,256,512]{
 for scale in [1,2]{
 let px=n*scale
 let bitmap=NSBitmapImageRep(bitmapDataPlanes:nil,pixelsWide:px,pixelsHigh:px,bitsPerSample:8,samplesPerPixel:4,hasAlpha:true,isPlanar:false,colorSpaceName:.deviceRGB,bytesPerRow:0,bitsPerPixel:0)!
 NSGraphicsContext.saveGraphicsState()
 NSGraphicsContext.current=NSGraphicsContext(bitmapImageRep:bitmap)
 NSGraphicsContext.current!.cgContext.scaleBy(x:Double(px)/1024,y:Double(px)/1024)
 let rect=NSBezierPath(roundedRect:NSRect(x:76,y:76,width:872,height:872),xRadius:199,yRadius:199)
 NSGradient(starting:NSColor(srgbRed:0.3,green:0.73,blue:1,alpha:1),ending:NSColor(srgbRed:0.08,green:0.25,blue:0.98,alpha:1))!.draw(in:rect,angle:-65)
 NSColor.white.setStroke()
 let screen=NSBezierPath(roundedRect:NSRect(x:214,y:350,width:596,height:403),xRadius:67,yRadius:67)
 screen.lineWidth=49;screen.stroke()
 func stroke(_ points:[NSPoint]){let p=NSBezierPath();p.lineJoinStyle = .round;p.lineCapStyle = .round;p.lineWidth=45;p.move(to:points[0]);for a in points.dropFirst(){p.line(to:a)};p.stroke()}
 stroke([NSPoint(x:405,y:251),NSPoint(x:619,y:251)])
 stroke([NSPoint(x:358,y:607),NSPoint(x:634,y:607),NSPoint(x:573,y:667)])
 stroke([NSPoint(x:666,y:496),NSPoint(x:390,y:496),NSPoint(x:451,y:436)])
 NSGraphicsContext.restoreGraphicsState()
 let filename="icon_\(n)x\(n)"+(scale==2 ? "@2x":"")+".png"
 try bitmap.representation(using:.png,properties:[:])!.write(to:URL(fileURLWithPath:dir+"/"+filename))
 }
}
