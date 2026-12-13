#!/bin/sh
# vmguest.sh turns a tart macOS guest on the test Mac into an extra smoke
# slot (VM_SLOTS in the Makefile). Run it from the PC after cloning the
# guest on the test Mac, for example:
#
#	ssh owl@mac.home.arpa tart clone ghcr.io/cirruslabs/macos-golden-gate-vanilla:27.2 bqui-vm1
#	tools/vmguest.sh bqui-vm1
#
# bqui-vm26 is a macOS 26 guest made the same way from
# ghcr.io/cirruslabs/macos-tahoe-vanilla:26.6.2: some AppKit behavior
# differs there (text layout cost, toolbar button shapes, control widths),
# and corporate Macs run macOS 26.
#
# It sizes the guest, keeps it running headless under a LaunchAgent,
# installs this PC's ssh key, and copies the test Mac's appearance and
# keyboard layouts so a smoke run sees the same setup on every slot.
#
# The guest runs without clipboard sharing (smoke flows copy and read the
# clipboard, and a shared one would leak between runs), without audio, and
# on the host-only network: the smoke run uses fixture data and needs no
# internet. Reach it with an ssh alias that hops through the test Mac:
#
#	Host bqui-vm1
#	  User admin
#	  IdentityFile ~/.ssh/id_ed25519_mac
#	  IdentitiesOnly yes
#	  ProxyCommand ssh -o BatchMode=yes owl@mac.home.arpa 'nc "$(/opt/homebrew/bin/tart ip bqui-vm1)" 22'
#
# Environment: VM_MINI (the Mini, as in the Makefile, default
# owl@mac.home.arpa; VM_HOST is not read, since it may name a guest),
# VM_KEY (the public key to install, default ~/.ssh/id_ed25519_mac.pub),
# VM_CPUS (4) and VM_MEMORY_MB (6144).
set -eu

vm=${1:?usage: vmguest.sh VM_NAME}
mini=${VM_MINI:-owl@mac.home.arpa}
key=${VM_KEY:-$HOME/.ssh/id_ed25519_mac.pub}
cpus=${VM_CPUS:-4}
memory=${VM_MEMORY_MB:-6144}
tart=/opt/homebrew/bin/tart
label=local.bqui.$vm

case $vm in
*[!A-Za-z0-9._-]* | '') echo "vmguest.sh: bad VM name '$vm'" >&2; exit 2 ;;
esac

mini_sh() { ssh -o BatchMode=yes "$mini" "$@"; }
guest_sh() {
	ssh -o BatchMode=yes -o StrictHostKeyChecking=accept-new \
		-o IdentitiesOnly=yes -i "${key%.pub}" \
		-o "UserKnownHostsFile=$HOME/.ssh/known_hosts" \
		-o "ProxyCommand=ssh -o BatchMode=yes $mini 'nc \"\$($tart ip $vm)\" 22'" \
		"admin@$vm" "$@"
}
wait_guest() {
	i=0
	until guest_sh true 2>/dev/null; do
		i=$((i + 1))
		if [ $i -gt 60 ]; then
			echo "vmguest.sh: $vm did not answer ssh within 5 minutes" >&2
			exit 1
		fi
		sleep 5
	done
}

echo "== size $vm: $cpus CPUs, $memory MB"
mini_sh "$tart stop $vm >/dev/null 2>&1; $tart set $vm --cpu $cpus --memory $memory --display 1920x1080"

echo "== LaunchAgent $label"
mini_sh "mkdir -p Library/LaunchAgents Library/Logs && cat > Library/LaunchAgents/$label.plist && \
	launchctl bootout gui/\$(id -u)/$label 2>/dev/null; \
	launchctl bootstrap gui/\$(id -u) Library/LaunchAgents/$label.plist" <<EOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key><string>$label</string>
	<key>ProgramArguments</key>
	<array>
		<string>$tart</string><string>run</string><string>--no-graphics</string>
		<string>--no-clipboard</string><string>--no-audio</string><string>--net-host</string>
		<string>$vm</string>
	</array>
	<key>RunAtLoad</key><true/>
	<key>KeepAlive</key><true/>
	<key>ProcessType</key><string>Interactive</string>
	<key>StandardOutPath</key><string>/tmp/$label.log</string>
	<key>StandardErrorPath</key><string>/tmp/$label.log</string>
</dict>
</plist>
EOF

echo "== wait for $vm's address"
mini_sh "$tart ip $vm --wait 300"

echo "== install $key"
if ! guest_sh true 2>/dev/null; then
	# The vanilla image has user admin with password admin and no guest
	# agent; expect ships with macOS. The spawned ssh reads its stdin from
	# expect's terminal, so the key travels inside the remote command.
	pub=$(cat "$key")
	case $pub in
	ssh-*) ;;
	*) echo "vmguest.sh: $key is not an ssh public key" >&2; exit 2 ;;
	esac
	case $pub in
	*[\'\"\\\$\`]*) echo "vmguest.sh: unexpected quote in $key" >&2; exit 2 ;;
	esac
	mini_sh "ip=\$($tart ip $vm) && /usr/bin/expect -c '
		set timeout 60
		spawn ssh -o StrictHostKeyChecking=accept-new -o UserKnownHostsFile=/dev/null -o PubkeyAuthentication=no admin@'\$ip' {mkdir -p .ssh && chmod 700 .ssh && { grep -qxF \"$pub\" .ssh/authorized_keys 2>/dev/null || echo \"$pub\" >> .ssh/authorized_keys; } && chmod 600 .ssh/authorized_keys}
		expect \"assword:\" { send \"admin\\r\" }
		expect eof
	'"
	wait_guest
fi

echo "== settings"
# Same appearance and keyboard layouts as the test Mac; no display or
# system sleep, Spotlight indexing or update checks to skew timings.
mini_sh "defaults export com.apple.HIToolbox -" | guest_sh "defaults import com.apple.HIToolbox -"
dark=$(mini_sh "defaults read -g AppleInterfaceStyle 2>/dev/null || true")
guest_sh "if [ '$dark' = Dark ]; then defaults write -g AppleInterfaceStyle Dark; else defaults delete -g AppleInterfaceStyle 2>/dev/null || true; fi; \
	sudo pmset -a sleep 0 displaysleep 0 disksleep 0 && \
	sudo mdutil -a -i off >/dev/null && \
	sudo softwareupdate --schedule off >/dev/null 2>&1; \
	defaults read /Library/Preferences/com.apple.loginwindow autoLoginUser"

echo "== reboot $vm to apply them"
guest_sh "sudo shutdown -r now" >/dev/null 2>&1 || true
sleep 20
wait_guest
sleep 20

echo "== check"
guest_sh 'printf "macOS %s, appearance %s, front app: " "$(sw_vers -productVersion)" "$(defaults read -g AppleInterfaceStyle 2>/dev/null || echo Light)"; lsappinfo info -only name "$(lsappinfo front)"'
