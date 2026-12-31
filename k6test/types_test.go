// Package k6test typechecks the journeys under testdata against rystic.d.ts.
// Rystic's own Shipyard journeys run them on the built k6-rystic. (RYS-12363)
package k6test

import (
	"bufio"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// tsc is the TypeScript compiler package.json pins; `npm ci` in
// tools/xk6-rystic installs it. Without it the type tests skip unless
// RYSTIC_REQUIRE_TSC=1.
func tsc(t *testing.T) string {
	t.Helper()
	bin := "../node_modules/.bin/tsc"
	if _, err := os.Stat(bin); err != nil {
		if os.Getenv("RYSTIC_REQUIRE_TSC") == "1" {
			t.Fatalf("RYSTIC_REQUIRE_TSC=1 but %s is missing: run npm ci in tools/xk6-rystic", bin)
		}
		t.Skip("no TypeScript compiler: run npm ci in tools/xk6-rystic")
	}
	return bin
}

// The sample journeys typecheck against rystic.d.ts and k6's own types.
func TestTheSampleJourneysTypecheck(t *testing.T) {
	out, err := exec.Command(tsc(t), "-p", "../tsconfig.json").CombinedOutput()
	if err != nil {
		t.Fatalf("tsc: %v\n%s", err, out)
	}
}

var tsError = regexp.MustCompile(`wrong\.spec\.ts\((\d+),\d+\): error TS\d+`)

// Every line the wrong journey marks WRONG fails to typecheck, and no other.
func TestTheTypesRefuseAWrongJourney(t *testing.T) {
	out, err := exec.Command(tsc(t), "-p", "testdata/wrong/tsconfig.json").CombinedOutput()
	if err == nil {
		t.Fatalf("tsc passed a journey with mistakes:\n%s", out)
	}
	var got []int
	for _, m := range tsError.FindAllStringSubmatch(string(out), -1) {
		n, _ := strconv.Atoi(m[1])
		if !slices.Contains(got, n) {
			got = append(got, n)
		}
	}
	f, err := os.Open("testdata/wrong/wrong.spec.ts")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var want []int
	sc := bufio.NewScanner(f)
	for n := 1; sc.Scan(); n++ {
		if strings.Contains(sc.Text(), "// WRONG") {
			want = append(want, n)
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	if len(want) < 6 || !slices.Equal(got, want) {
		t.Errorf("lines refused %v, want %v\n%s", got, want, out)
	}
}
