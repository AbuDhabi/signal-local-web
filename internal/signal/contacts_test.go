package signal

import "testing"

func TestDisplayNamePriority(t *testing.T) {
	cases := []struct {
		contact Contact
		want    string
	}{
		{Contact{NickName: "Nick", Name: "Full", Number: "+12025550102"}, "Nick"},
		{Contact{Name: "Full", Number: "+12025550102"}, "Full"},
		{Contact{Profile: &Profile{GivenName: "Given", FamilyName: "Family"}, Number: "+12025550102"}, "Given Family"},
		{Contact{Profile: &Profile{GivenName: "Solo"}, Number: "+12025550102"}, "Solo"},
		{Contact{Number: "+12025550102"}, "+12025550102"},
		{Contact{}, "Unknown"},
	}
	for _, tc := range cases {
		if got := DisplayName(tc.contact); got != tc.want {
			t.Fatalf("DisplayName(%+v) = %q, want %q", tc.contact, got, tc.want)
		}
	}
}
