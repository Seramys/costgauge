from PIL import Image
import struct
base = 'E:/idea/meter/docs/assets/brand/'
src = Image.open(base + 'logo-owl-trans.png').convert('RGBA')
sizes = [16, 20, 24, 32, 40, 48, 64, 128, 256]
pngs = []
for s in sizes:
    im = src.resize((s, s), Image.LANCZOS)
    p = base + f'owl_i{s}.png'
    im.save(p)
    pngs.append((s, open(p, 'rb').read()))
hdr = struct.pack('<HHH', 0, 1, len(pngs))
off = 6 + 16 * len(pngs)
entries = b''; blobs = b''
for s, png in pngs:
    w = 0 if s >= 256 else s
    entries += struct.pack('<BBBBHHII', w & 0xff, w & 0xff, 0, 0, 1, 32, len(png), off)
    blobs += png; off += len(png)
ico = hdr + entries + blobs
for p in ['E:/idea/meter/desktop-electron/appicon.ico', 'E:/idea/meter/desktop/build/appicon.ico', base + 'appicon-owl.ico']:
    open(p, 'wb').write(ico)
# preview strip on light-gray
strip = Image.new('RGBA', (4 * (48 * 6) + 50, 48 * 6 + 20), (245, 245, 248, 255))
x = 10
for s in [16, 24, 32, 48]:
    im = Image.open(base + f'owl_i{s}.png').convert('RGBA').resize((s * 6, s * 6), Image.NEAREST)
    strip.alpha_composite(im, (x, 10)); x += s * 6 + 10
strip.save(base + 'icon-preview-real.png')
print('ico rebuilt from detailed owl; preview saved')
