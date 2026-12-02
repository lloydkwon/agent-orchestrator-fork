package ladompx

import (
	"strconv"
	"strings"
)

// cuaNamePrefix 는 cua-driver 가 만드는 MPX 마스터 이름의 머리다(«CUA v1… pointer»).
const cuaNamePrefix = "CUA "

// listDecorations 는 xinput list --short 가 장치 이름 앞에 붙이는 나무 그림 글자다.
const listDecorations = "⎡⎣⎜↳∼~ "

// masterDevice 는 xinput list --short 의 마스터 장치 한 줄이다.
type masterDevice struct {
	name    string
	id      int
	pointer bool // true 면 마스터 포인터, false 면 마스터 키보드
	pairID  int  // 짝 마스터의 id
}

// cuaGroup 은 이름이 "CUA " 로 시작하는 마스터 포인터와 그 짝 키보드다.
type cuaGroup struct {
	name       string
	pointerID  int
	keyboardID int
}

// parseMasters 는 xinput list --short 출력에서 마스터 장치만 꺼낸다.
// 한 줄의 꼴은 «⎡ 이름(40칸까지 채움)\tid=2\t[master pointer  (3)]» 이다.
// 슬레이브, 떠 있는 장치, 읽지 못한 줄은 버린다.
func parseMasters(out string) []masterDevice {
	var masters []masterDevice
	for _, line := range strings.Split(out, "\n") {
		if dev, ok := parseMasterLine(line); ok {
			masters = append(masters, dev)
		}
	}
	return masters
}

func parseMasterLine(line string) (masterDevice, bool) {
	idx := strings.LastIndex(line, "\tid=")
	if idx < 0 {
		return masterDevice{}, false
	}
	idPart, rolePart, found := strings.Cut(line[idx+len("\tid="):], "\t")
	if !found {
		return masterDevice{}, false
	}
	id, err := strconv.Atoi(strings.TrimSpace(idPart))
	if err != nil {
		return masterDevice{}, false
	}
	// rolePart 는 «[master pointer  (3)]» 다.
	fields := strings.Fields(strings.Trim(strings.TrimSpace(rolePart), "[]"))
	if len(fields) != 3 || fields[0] != "master" {
		return masterDevice{}, false
	}
	pair, err := strconv.Atoi(strings.Trim(fields[2], "()"))
	if err != nil {
		return masterDevice{}, false
	}
	if fields[1] != "pointer" && fields[1] != "keyboard" {
		return masterDevice{}, false
	}
	name := strings.TrimRight(strings.TrimLeft(line[:idx], listDecorations), " \t")
	return masterDevice{name: name, id: id, pointer: fields[1] == "pointer", pairID: pair}, true
}

// cuaGroups 는 이름이 "CUA " 로 시작하는 마스터 포인터와 그 짝 키보드를 고른다.
// 기본 «Virtual core pointer» 같은 다른 마스터는 고르지 않는다.
func cuaGroups(masters []masterDevice) []cuaGroup {
	var groups []cuaGroup
	for _, m := range masters {
		if m.pointer && strings.HasPrefix(m.name, cuaNamePrefix) {
			groups = append(groups, cuaGroup{name: m.name, pointerID: m.id, keyboardID: m.pairID})
		}
	}
	return groups
}

// displayAddr 는 DISPLAY 값을 읽은 것이다. 이 기계의 X 서버로 가는 호스트(빈 값,
// unix, localhost)는 모두 빈 host 로 줄여, 같은 화면이면 같은 값이 된다.
type displayAddr struct {
	host   string
	number int // 화면 번호(":1.0" 의 1)
}

// isLocalHost 는 DISPLAY 호스트가 이 기계의 X 서버를 가리키는지 본다. localhost 는
// TCP 지만 같은 번호면 같은 서버일 수 있어 같은 화면 쪽으로 센다(확신이 없으면 남긴다).
func isLocalHost(host string) bool {
	switch host {
	case "", "unix", "localhost", "127.0.0.1":
		return true
	default:
		return false
	}
}

// parseDisplay 는 DISPLAY 값을 읽는다. ":1", ":1.0", "unix:1" 은 모두 같은 화면 1 이다.
// 읽을 수 없는 꼴(소켓 경로 등)이면 ok 가 false 다.
func parseDisplay(v string) (addr displayAddr, ok bool) {
	v = strings.TrimSpace(v)
	idx := strings.LastIndex(v, ":")
	if idx < 0 {
		return displayAddr{}, false
	}
	numPart, _, _ := strings.Cut(v[idx+1:], ".")
	n, err := strconv.Atoi(numPart)
	if err != nil || n < 0 {
		return displayAddr{}, false
	}
	host := strings.ToLower(v[:idx])
	if isLocalHost(host) {
		host = ""
	}
	return displayAddr{host: host, number: n}, true
}
