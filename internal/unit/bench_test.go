package unit

import (
	"fmt"
	"testing"
	"time"
)

func benchTree(b *testing.B, services int) Host {
	b.Helper()
	tr := newTree(b)
	for i := range services {
		svc := fmt.Sprintf("svc-%03d.service", i)
		tr.install(svc, fmt.Sprintf(`[Unit]
Description=Service %d
After=network-online.target svc-%03d.service
Wants=network-online.target
Documentation=https://example.invalid

[Service]
Type=simple
Environment=PATH=/run/wrappers/bin:/run/current-system/sw/bin "GREETING=hello world"
Environment=XDG_CONFIG_HOME=%%h/.config
ExecStartPre=-/bin/mkdir -p %%t/svc-%d
ExecStart=/nix/store/x-svc/bin/svc --instance %%n --state %%S/svc --runtime %%t
ExecReload=/bin/kill -HUP $MAINPID
Restart=on-failure
RestartSec=5
ProtectSystem=strict
PrivateTmp=yes

[Install]
WantedBy=default.target
`, i, (i+1)%services, i), "default.target")
		tr.link(svc+".d/override.conf", tr.write(fmt.Sprintf("override-%d.conf", i), "[Service]\nRestartSec=\\\n  7\nEnvironment=EXTRA=1\n"))
		if i%4 == 0 {
			timer := fmt.Sprintf("svc-%03d.timer", i)
			tr.install(timer, "[Timer]\nOnCalendar=*-*-* 04:00:00\nOnCalendar=Mon..Fri 09:00\nPersistent=true\nRandomizedDelaySec=10min\n[Unit]\nDescription=Timer\n", "timers.target")
		}
	}
	tr.link("service.d/10-all.conf", tr.write("all.conf", "[Unit]\nStartLimitBurst=10\n"))
	return tr.host
}

func BenchmarkLoad(b *testing.B) {
	host := benchTree(b, 300)
	b.ReportAllocs()
	for b.Loop() {
		set, err := Load(host, time.UTC)
		if err != nil {
			b.Fatal(err)
		}
		if len(set.Errors) != 0 {
			b.Fatalf("load errors: %v", set.Errors)
		}
	}
}

func BenchmarkCalendarNext(b *testing.B) {
	from := time.Date(2026, 11, 21, 10, 30, 15, 0, time.UTC)
	for _, spec := range []string{"minutely", "weekly", "*-02~01 03:00", "Mon..Fri *-*-* 09:00:00", "*-*-29 12:00"} {
		cal, err := ParseCalendar(spec, time.UTC)
		if err != nil {
			b.Fatal(err)
		}
		b.Run(spec, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if _, ok := cal.Next(from); !ok {
					b.Fatal("never elapses")
				}
			}
		})
	}
}

func BenchmarkParseCalendar(b *testing.B) {
	b.ReportAllocs()
	for b.Loop() {
		if _, err := ParseCalendar("Mon..Fri *-*-1,15 09,17:00/15:00", time.UTC); err != nil {
			b.Fatal(err)
		}
	}
}
