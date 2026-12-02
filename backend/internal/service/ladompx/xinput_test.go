package ladompx

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
)

// masterLine 은 xinput list --short 의 마스터 줄을 실제 꼴(이름 40칸, 탭)로 만든다.
func masterLine(name string, id int, kind string, pair int) string {
	prefix := "⎡ "
	if kind == "keyboard" {
		prefix = "⎣ "
	}
	return fmt.Sprintf("%s%-40s\tid=%d\t[master %-8s (%d)]\n", prefix, name, id, kind, pair)
}

// slaveLine 은 슬레이브 줄을 만든다.
func slaveLine(name string, id int, kind string, master int) string {
	prefix := "⎜   ↳ "
	if kind == "keyboard" {
		prefix = "    ↳ "
	}
	return fmt.Sprintf("%s%-40s\tid=%d\t[slave  %-8s (%d)]\n", prefix, name, id, kind, master)
}

// humanList 는 이 기계의 사람 화면과 같은 꼴의 기본 한 벌이다.
var humanList = masterLine("Virtual core pointer", 2, "pointer", 3) +
	slaveLine("Virtual core XTEST pointer", 4, "pointer", 2) +
	slaveLine("Logitech G Pro Gaming Mouse", 7, "pointer", 2) +
	slaveLine("Logitech G Pro Gaming Mouse Keyboard", 8, "pointer", 2) +
	masterLine("Virtual core keyboard", 3, "keyboard", 2) +
	slaveLine("Virtual core XTEST keyboard", 5, "keyboard", 3) +
	slaveLine("C-Media Electronics Inc. USB2.0 High-Speed True HD Audio", 6, "keyboard", 3) +
	slaveLine("Topre REALFORCE 108 US", 10, "keyboard", 3)

// cuaPair 는 cua-driver 가 남기는 «CUA» 묶음 한 벌이다(포인터 id, 키보드 id+1).
func cuaPair(name string, pointerID int) string {
	keyboardID := pointerID + 1
	return masterLine(name+" pointer", pointerID, "pointer", keyboardID) +
		slaveLine(name+" XTEST pointer", pointerID+2, "pointer", pointerID) +
		masterLine(name+" keyboard", keyboardID, "keyboard", pointerID) +
		slaveLine(name+" XTEST keyboard", pointerID+3, "keyboard", keyboardID)
}

var defaultMasters = []masterDevice{
	{name: "Virtual core pointer", id: 2, pointer: true, pairID: 3},
	{name: "Virtual core keyboard", id: 3, pointer: false, pairID: 2},
}

func TestParseMastersDefaultPair(t *testing.T) {
	got := parseMasters(humanList)
	if !reflect.DeepEqual(got, defaultMasters) {
		t.Fatalf("masters = %+v, want %+v", got, defaultMasters)
	}
	if groups := cuaGroups(got); len(groups) != 0 {
		t.Fatalf("cuaGroups = %+v, want none", groups)
	}
}

// 실제 Xvfb 가 낸 줄을 바이트 그대로 읽는다(2026-12-02, xinput 1.6.4).
func TestParseMastersRealXinputBytes(t *testing.T) {
	out := "⎡ CUA v1 probe pointer                    \tid=8\t[master pointer  (9)]\n" +
		"⎜   ↳ CUA v1 probe XTEST pointer              \tid=10\t[slave  pointer  (8)]\n" +
		"⎣ CUA v1 probe keyboard                   \tid=9\t[master keyboard (8)]\n" +
		"    ↳ CUA v1 probe XTEST keyboard             \tid=11\t[slave  keyboard (9)]\n"
	want := []cuaGroup{{name: "CUA v1 probe pointer", pointerID: 8, keyboardID: 9}}
	if got := cuaGroups(parseMasters(out)); !reflect.DeepEqual(got, want) {
		t.Fatalf("cuaGroups = %+v, want %+v", got, want)
	}
}

func TestParseMastersWithCUAPair(t *testing.T) {
	got := parseMasters(humanList + cuaPair("CUA v1 4821", 16))
	want := append(append([]masterDevice{}, defaultMasters...),
		masterDevice{name: "CUA v1 4821 pointer", id: 16, pointer: true, pairID: 17},
		masterDevice{name: "CUA v1 4821 keyboard", id: 17, pointer: false, pairID: 16},
	)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("masters = %+v, want %+v", got, want)
	}
	wantGroups := []cuaGroup{{name: "CUA v1 4821 pointer", pointerID: 16, keyboardID: 17}}
	if groups := cuaGroups(got); !reflect.DeepEqual(groups, wantGroups) {
		t.Fatalf("cuaGroups = %+v, want %+v", groups, wantGroups)
	}
}

func TestParseMastersIgnoresSlaveDifferences(t *testing.T) {
	otherSlaves := masterLine("Virtual core pointer", 2, "pointer", 3) +
		slaveLine("Virtual core XTEST pointer", 4, "pointer", 2) +
		slaveLine("Xvfb mouse", 6, "pointer", 2) +
		masterLine("Virtual core keyboard", 3, "keyboard", 2) +
		slaveLine("Virtual core XTEST keyboard", 5, "keyboard", 3) +
		slaveLine("Xvfb keyboard", 7, "keyboard", 3) +
		"∼ Some floating device                     \tid=20\t[floating slave]\n"
	if got := parseMasters(otherSlaves); !reflect.DeepEqual(got, defaultMasters) {
		t.Fatalf("masters = %+v, want %+v", got, defaultMasters)
	}
}

func TestCUAGroupsChoosesOnlyCUAPointers(t *testing.T) {
	out := humanList +
		cuaPair("Second seat", 30) + // CUA 가 아닌 마스터
		masterLine("CUAX pointer", 40, "pointer", 41) + // 머리가 «CUA » 가 아님
		masterLine("CUAX keyboard", 41, "keyboard", 40) +
		cuaPair("CUA v1 7", 50)
	want := []cuaGroup{{name: "CUA v1 7 pointer", pointerID: 50, keyboardID: 51}}
	if got := cuaGroups(parseMasters(out)); !reflect.DeepEqual(got, want) {
		t.Fatalf("cuaGroups = %+v, want %+v", got, want)
	}
}

func TestParseMastersLongNameAndJunk(t *testing.T) {
	long := strings.Repeat("N", 52)
	out := "xinput: some warning\n\n" + masterLine("CUA "+long, 12, "pointer", 13) + "⎡ broken\tid=x\t[master pointer  (3)]\n"
	want := []masterDevice{{name: "CUA " + long, id: 12, pointer: true, pairID: 13}}
	if got := parseMasters(out); !reflect.DeepEqual(got, want) {
		t.Fatalf("masters = %+v, want %+v", got, want)
	}
}

func TestParseDisplay(t *testing.T) {
	cases := []struct {
		in   string
		want displayAddr
		ok   bool
	}{
		{":1", displayAddr{number: 1}, true},
		{":1.0", displayAddr{number: 1}, true},
		{"unix:1", displayAddr{number: 1}, true},
		{"unix:1.0", displayAddr{number: 1}, true},
		{"localhost:1", displayAddr{number: 1}, true},
		{" :1 ", displayAddr{number: 1}, true},
		{":90", displayAddr{number: 90}, true},
		{"otherhost:1", displayAddr{host: "otherhost", number: 1}, true},
		{"", displayAddr{}, false},
		{"garbage", displayAddr{}, false},
		{":x", displayAddr{}, false},
		{"/tmp/.X11-unix/X1", displayAddr{}, false},
	}
	for _, tc := range cases {
		got, ok := parseDisplay(tc.in)
		if ok != tc.ok || got != tc.want {
			t.Errorf("parseDisplay(%q) = %+v, %v; want %+v, %v", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}

func TestCanUseDisplay(t *testing.T) {
	cases := []struct {
		name string
		proc cuaDriverProc
		want bool
	}{
		{"same display", cuaDriverProc{display: ":1"}, true},
		{"same display with screen", cuaDriverProc{display: ":1.0"}, true},
		{"same display via unix", cuaDriverProc{display: "unix:1"}, true},
		{"worker display", cuaDriverProc{display: ":90"}, false},
		{"remote host", cuaDriverProc{display: "otherhost:1"}, false},
		{"empty DISPLAY", cuaDriverProc{display: ""}, true},
		{"unparsable DISPLAY", cuaDriverProc{display: "garbage"}, true},
		{"environ unreadable", cuaDriverProc{display: ":90", environErr: fmt.Errorf("permission denied")}, true},
	}
	for _, tc := range cases {
		if got := tc.proc.canUseDisplay(":1"); got != tc.want {
			t.Errorf("%s: canUseDisplay = %v, want %v", tc.name, got, tc.want)
		}
	}
}
