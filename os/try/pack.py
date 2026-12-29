import sys,struct
# pack.py <out> <path inside>=<file>...
items=[a.split('=',1) for a in sys.argv[2:]]; page=lambda n:(n+4095)&~4095
at=page(64+128*len(items)); head=b'BUDDYFS1'+struct.pack('<Q',len(items)); head+=bytes(64-len(head)); body=b''; data=[]
for name,f in items:
    d=open(f,'rb').read(); n=name.encode(); assert len(n)<112
    head+=n+bytes(112-len(n))+struct.pack('<QQ',at,len(d)); data.append((at,d)); at+=page(len(d))
with open(sys.argv[1],'wb') as o:
    o.write(head)
    for a,d in data: o.seek(a); o.write(d)
    o.truncate(at)
