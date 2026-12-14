#!/usr/bin/env python3
"""Mint a KGPanel auth token. Reads the HMAC secret from the panel's unit file.

Panel tokens are stateless: base64url(json claims) + "." + base64url(hmac-sha256).
Nothing is stored server-side, so this is all that is needed.
"""
import base64, hmac, hashlib, json, re, sys, time

unit = open("/etc/systemd/system/kgpanel.service").read()
m = re.search(r"--secret[= ]([A-Za-z0-9]+)", unit)
if not m:
    sys.exit("no --secret found in kgpanel.service")
secret = m.group(1)

sub = sys.argv[1] if len(sys.argv) > 1 else "8ecd13f4b46ed7cd"
days = int(sys.argv[2]) if len(sys.argv) > 2 else 30

payload = base64.urlsafe_b64encode(
    json.dumps({"sub": sub, "exp": int(time.time()) + days * 86400},
               separators=(",", ":")).encode()
).rstrip(b"=").decode()
mac = hmac.new(secret.encode(), payload.encode(), hashlib.sha256).digest()
print(payload + "." + base64.urlsafe_b64encode(mac).rstrip(b"=").decode())
