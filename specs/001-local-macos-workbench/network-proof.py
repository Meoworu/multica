import json
import os
import socket
import subprocess
import threading
import uuid

token = uuid.uuid4().hex[:12]
network = 'quna10-proof-' + token
server = network + '-server'
client = network + '-client'
image = 'redis:7-alpine'
created_network = False

def docker(*args, expected=0, timeout=25):
    result = subprocess.run(['docker', *args], capture_output=True, text=True, timeout=timeout)
    if result.returncode != expected:
        raise RuntimeError(f'{args[0]} returned {result.returncode}: {result.stderr[:1000]}')
    return result.stdout.strip()

host_override = os.environ.get('DOCKER_HOST', '')
if host_override and not host_override.startswith('unix://'):
    raise SystemExit('Refusing a non-local DOCKER_HOST')
context = docker('context', 'show')
endpoint = json.loads(docker('context', 'inspect', context, '--format', '{{json .Endpoints.docker.Host}}'))
if not endpoint.startswith('unix://'):
    raise SystemExit('Refusing a non-local Docker context')

try:
    docker('image', 'inspect', image)
    docker('network', 'create', '--internal', '--label', 'quna10.probe=' + token, network)
    created_network = True
    docker('run', '-d', '--name', server, '--label', 'quna10.probe=' + token,
           '--pull', 'never', '--network', network, '--read-only', '--tmpfs', '/data',
           image, 'redis-server', '--save', '', '--appendonly', 'no')
    result = docker('run', '--rm', '--name', client, '--label', 'quna10.probe=' + token,
                    '--pull', 'never', '--network', network, '--read-only', image,
                    'redis-cli', '-h', server, 'PING')
    assert result == 'PONG', result
    print('PASS: internal container connectivity', flush=True)
    with socket.socket() as listener:
        listener.bind(('127.0.0.1', 0))
        listener.listen(1)
        listener.settimeout(10)
        errors = []
        def relay():
            try:
                connection, _ = listener.accept()
                with connection:
                    connection.settimeout(10)
                    request = connection.recv(1024)
                    result = subprocess.run(['docker', 'exec', '-i', server, 'sh', '-c', 'nc -w 2 127.0.0.1 6379'], input=request, capture_output=True, timeout=10)
                    assert result.returncode == 0, result.stderr
                    connection.sendall(result.stdout)
            except BaseException as e:
                errors.append(e)
        worker = threading.Thread(target=relay)
        worker.start()
        try:
            with socket.create_connection(listener.getsockname(), timeout=10) as connection:
                connection.settimeout(10)
                connection.sendall(b'*1\r\n$4\r\nPING\r\n')
                assert connection.recv(64) == b'+PONG\r\n'
        finally:
            worker.join(timeout=15)
        assert not worker.is_alive()
        assert not errors, errors
    print('PASS: host loopback relay over Docker exec stdio accepts PING', flush=True)
    details = json.loads(docker('network', 'inspect', network))[0]
    assert details['Internal'] is True
    assert details['EnableIPv6'] is False
    routes = docker('exec', server, 'cat', '/proc/net/route')
    for line in routes.splitlines()[1:]:
        assert line.split()[1] != '00000000', 'unexpected default IPv4 route'
    print('PASS: internal network has no default IPv4 route', flush=True)
    docker('exec', server, 'sh', '-c', 'nc -z -w 2 1.1.1.1 443', expected=1, timeout=10)
    print('PASS: external IPv4 TCP probe denied', flush=True)
finally:
    for name in (client, server):
        check = subprocess.run(['docker', 'inspect', '--format', '{{index .Config.Labels "quna10.probe"}}', name], capture_output=True, text=True, timeout=10)
        if check.returncode == 0 and check.stdout.strip() == token:
            docker('rm', '-f', name)
    if created_network:
        docker('network', 'rm', network)
    print('Cleanup complete for owned probe resources', flush=True)
