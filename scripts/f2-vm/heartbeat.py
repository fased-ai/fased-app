import os, socket, time
if os.getppid() != 1 or os.getuid() != 1000 or not os.path.isfile('/exercise.py'):
    raise RuntimeError('guest heartbeat only')
i = int(os.environ['node'])
b = open('/proc/sys/kernel/random/boot_id').read().strip()
print('BOOT', i, b, os.getuid())
s = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
s.bind(('', 7891))
s.settimeout(0.1)
peer = ('192.0.2.' + str(3 - i), 7891)
up = False
last = 0
while True:
    try:
        s.sendto(b.encode(), peer)
        data, addr = s.recvfrom(128)
        if addr == peer:
            if not up:
                print('LINK UP', data.decode())
            up = True
            last = time.monotonic()
    except OSError:
        if up and time.monotonic() - last > 1:
            print('LINK DOWN')
            up = False
    time.sleep(0.06)
