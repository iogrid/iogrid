# For "source", when the phone is up and inside() is there: a stand-in for our server (stand-in.py). Only this phone believes it.
# stand_in -I: from now on the phone asks the stand-in; stand_in -D: our server again.
phone=$(docker inspect -f '{{.State.Pid}}' iogrid-phone)
# The phone's own iptables finds no tables in this kernel. That of the machine works in the phone's network too, but it
# cannot tell the apps apart: what counts is where a packet wants to go.
table() { sudo -n nsenter -t "$phone" -n iptables -w "$@"; }
server=$(python3 -I -c 'import socket; print(socket.gethostbyname("api.iogrid.org"))')
stand_in() { table -t nat "$1" OUTPUT -p tcp -d "$server" --dport 443 -j DNAT --to-destination 127.0.0.1:8443; }
# Signs the phone in without a mailbox: the stand-in takes any digits. Its key is a real one, for the VPN of our server afterwards:
# device.json is what that has answered to "POST /api/v1/vpn/devices" for this trial. Nobody prints it, and it is ended after the trial.
sign_in() {
  [ -s device.json ] || { echo "no device.json: nobody can sign in"; exit 1; }
  stand_in -I
  hand tap Email; inside 'input text somebody@example.org'; hand tap Continue; sleep 4; pic digits
  inside 'input text 123456'; sleep 5
  stand_in -D
  hand has Connect || { echo "not signed in"; exit 1; }
}

openssl req -x509 -newkey rsa:2048 -nodes -days 2 -subj /CN=api.iogrid.org -addext subjectAltName=DNS:api.iogrid.org,DNS:releases.iogrid.org -keyout stand-in.key -out stand-in.pem 2>/dev/null
believed=$(openssl x509 -subject_hash_old -noout -in stand-in.pem).0
inside 'mkdir -p /data/local/tmp/ca; cp /apex/com.android.conscrypt/cacerts/* /data/local/tmp/ca/'
docker cp -q stand-in.pem "iogrid-phone:/data/local/tmp/ca/$believed" 2>/dev/null || docker exec -i iogrid-phone /system/bin/sh -c "cat >/data/local/tmp/ca/$believed" <stand-in.pem
# Its nsenter takes every option for its own.
inside 'chmod 755 /data/local/tmp/ca; chmod 644 /data/local/tmp/ca/*
  echo "mount --bind /data/local/tmp/ca /apex/com.android.conscrypt/cacerts" >/data/local/tmp/believe.sh
  for p in $(pidof zygote64) $(pidof zygote); do nsenter --mount=/proc/$p/ns/mnt /system/bin/sh /data/local/tmp/believe.sh && echo "believed by what $p starts"; done'
curl -s -m 20 https://api.iogrid.org/v1/vpn/regions >regions.json; wc -c regions.json
sudo -n nsenter -t "$phone" -n python3 -I "$PWD/stand-in.py" "$PWD" >stand-in.log 2>&1 &
