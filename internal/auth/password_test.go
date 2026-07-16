package auth

import "testing"

func TestPasswordRoundTrip(t *testing.T) {
	hash, err := HashPassword("Valid-password-42!")
	if err != nil {
		t.Fatal(err)
	}
	valid, err := VerifyPassword(hash, "Valid-password-42!")
	if err != nil || !valid {
		t.Fatalf("valid password rejected: valid=%v err=%v", valid, err)
	}
	valid, err = VerifyPassword(hash, "Wrong-password-42!")
	if err != nil || valid {
		t.Fatalf("wrong password accepted: valid=%v err=%v", valid, err)
	}
}

func TestValidatePassword(t *testing.T) {
	for _, password := range []string{"short", "alllowercase42!", "ALLUPPERCASE42!", "NoDigitsHere!", "NoSymbolsHere42"} {
		if ValidatePassword(password) == nil {
			t.Fatalf("weak password accepted: %q", password)
		}
	}
}
