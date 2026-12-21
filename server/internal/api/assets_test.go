package api

import (
	"bytes"
	"net/http"
	"net/url"
	"testing"
	"time"
)

func TestCommunityAssetsLocalAndFederated(t *testing.T) {
	// Local hosted community.
	ts := newTestAPI(t, "open")
	base := ts.URL
	alice, _, _ := registerUser(t, base, "alice")
	bob, _, _ := registerUser(t, base, "bob")
	communityID, _, _ := mustCreateCommunity(t, base, alice, map[string]any{
		"name": "Assets", "join_policy": "open", "visibility": "unlisted",
	})
	resp, _ := doReq(t, "POST", base+"/api/v1/communities/"+communityID+"/join", bob, map[string]any{})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("bob join: %d", resp.StatusCode)
	}

	img := []byte("\x89PNG\r\n\x1a\nemoji-image-data")
	att := uploadAttachment(t, base, alice, "party.png", "image/png", img)

	// Non-managers cannot create assets.
	resp, _ = doReq(t, "POST", base+"/api/v1/communities/"+communityID+"/assets", bob, map[string]any{
		"kind": "emoji", "name": "party", "attachment_id": att["attachment_id"],
	})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("non-manager asset create status=%d", resp.StatusCode)
	}
	resp, out := doReq(t, "POST", base+"/api/v1/communities/"+communityID+"/assets", alice, map[string]any{
		"kind": "emoji", "name": "Party", "attachment_id": att["attachment_id"],
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create asset: %d %v", resp.StatusCode, out)
	}
	asset := out["asset"].(map[string]any)
	assetID := asset["asset_id"].(string)
	if asset["name"] != "party" || asset["kind"] != "emoji" {
		t.Fatalf("unexpected asset: %v", asset)
	}

	// Duplicate name and reused attachment are rejected.
	att2 := uploadAttachment(t, base, alice, "other.png", "image/png", []byte("other"))
	resp, _ = doReq(t, "POST", base+"/api/v1/communities/"+communityID+"/assets", alice, map[string]any{
		"kind": "emoji", "name": "party", "attachment_id": att2["attachment_id"],
	})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("duplicate asset name status=%d", resp.StatusCode)
	}

	// Members can list and fetch the image.
	resp, out = doReq(t, "GET", base+"/api/v1/communities/"+communityID+"/assets", bob, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list assets: %d %v", resp.StatusCode, out)
	}
	emojis := out["emojis"].([]any)
	if len(emojis) != 1 || emojis[0].(map[string]any)["asset_id"] != assetID {
		t.Fatalf("unexpected asset list: %v", out)
	}
	imgResp, imgData := rawReq(t, "GET", base+"/api/v1/communities/"+communityID+"/assets/"+assetID+"/image", bob, "", nil)
	if imgResp.StatusCode != http.StatusOK || !bytes.Equal(imgData, img) || imgResp.Header.Get("Content-Type") != "image/png" {
		t.Fatalf("asset image fetch: %d %q", imgResp.StatusCode, imgResp.Header.Get("Content-Type"))
	}

	// Delete removes it from listings and image endpoint.
	resp, out = doReq(t, "DELETE", base+"/api/v1/communities/"+communityID+"/assets/"+assetID, alice, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete asset: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "GET", base+"/api/v1/communities/"+communityID+"/assets", alice, nil)
	if resp.StatusCode != http.StatusOK || len(out["emojis"].([]any)) != 0 || len(out["stickers"].([]any)) != 0 {
		t.Fatalf("list after delete: %d %v", resp.StatusCode, out)
	}
	imgResp, _ = rawReq(t, "GET", base+"/api/v1/communities/"+communityID+"/assets/"+assetID+"/image", bob, "", nil)
	if imgResp.StatusCode != http.StatusNotFound {
		t.Fatalf("deleted asset image status=%d", imgResp.StatusCode)
	}

	// Federated asset created by a remote moderator.
	A := startFedServer(t)
	B := startFedServer(t)
	aliceA, _, _ := registerUser(t, A.url, "alice")
	bobB, _, _ := registerUser(t, B.url, "bob")
	fedCommunityID, _, _ := mustCreateCommunity(t, A.url, aliceA, map[string]any{
		"name": "Fed Assets", "localpart": "fedassets", "join_policy": "open", "visibility": "public",
	})
	resp, out = doReq(t, "GET", B.url+"/api/v1/communities/resolve?handle="+url.QueryEscape("!"+"fedassets@"+A.name), bobB, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("resolve: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "POST", B.url+"/api/v1/communities/"+fedCommunityID+"/join", bobB, map[string]any{})
	if resp.StatusCode != http.StatusOK || out["status"] != "joined" {
		t.Fatalf("bob join fed: %d %v", resp.StatusCode, out)
	}
	// Grant bob manage_community on the host so he can create a remote asset.
	resp, out = doReq(t, "GET", A.url+"/api/v1/communities/"+fedCommunityID+"/roles", aliceA, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("roles: %d %v", resp.StatusCode, out)
	}
	// Use an existing role? Create a manager role and assign to bob via host API.
	resp, out = doReq(t, "POST", A.url+"/api/v1/communities/"+fedCommunityID+"/roles", aliceA, map[string]any{
		"name": "Managers", "permissions": []string{"manage_community", "send_messages"}, "position": 10, "color": "#8bf3e6", "mentionable": true,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create role: %d %v", resp.StatusCode, out)
	}
	roleID := out["role"].(map[string]any)["role_id"].(string)
	bobHandle := "bob@" + B.name
	resp, out = doReq(t, "PATCH", A.url+"/api/v1/communities/"+fedCommunityID+"/members/"+url.PathEscape(bobHandle), aliceA, map[string]any{"roles": []string{roleID}})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("assign role: %d %v", resp.StatusCode, out)
	}
	waitFor(t, 5*time.Second, "B replica sees bob's manager role", func() bool {
		r, o := doReq(t, "GET", B.url+"/api/v1/communities/"+fedCommunityID, bobB, nil)
		if r.StatusCode != http.StatusOK {
			return false
		}
		c, _ := o["community"].(map[string]any)
		perms, _ := c["permissions"].([]any)
		for _, p := range perms {
			if p == "manage_community" {
				return true
			}
		}
		return false
	})
	// Bob uploads a sticker on his home server and creates it for the remote community.
	stickerImg := []byte("GIF89a-sticker")
	attB := uploadAttachment(t, B.url, bobB, "wave.gif", "image/gif", stickerImg)
	resp, out = doReq(t, "POST", B.url+"/api/v1/communities/"+fedCommunityID+"/assets", bobB, map[string]any{
		"kind": "sticker", "name": "wave", "attachment_id": attB["attachment_id"],
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("remote sticker create: %d %v", resp.StatusCode, out)
	}
	stickerID := out["asset"].(map[string]any)["asset_id"].(string)
	// Host and participant see the sticker.
	resp, out = doReq(t, "GET", A.url+"/api/v1/communities/"+fedCommunityID+"/assets", aliceA, nil)
	if resp.StatusCode != http.StatusOK || len(out["stickers"].([]any)) != 1 {
		t.Fatalf("host stickers: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "GET", B.url+"/api/v1/communities/"+fedCommunityID+"/assets", bobB, nil)
	if resp.StatusCode != http.StatusOK || len(out["stickers"].([]any)) != 1 {
		t.Fatalf("replica stickers: %d %v", resp.StatusCode, out)
	}
	// Replica proxies the image from the host.
	imgResp, imgData = rawReq(t, "GET", B.url+"/api/v1/communities/"+fedCommunityID+"/assets/"+stickerID+"/image", bobB, "", nil)
	if imgResp.StatusCode != http.StatusOK || !bytes.Equal(imgData, stickerImg) || imgResp.Header.Get("Content-Type") != "image/gif" {
		t.Fatalf("remote sticker image: %d %q len=%d", imgResp.StatusCode, imgResp.Header.Get("Content-Type"), len(imgData))
	}
	// Host deletion propagates.
	resp, out = doReq(t, "DELETE", A.url+"/api/v1/communities/"+fedCommunityID+"/assets/"+stickerID, aliceA, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("host delete sticker: %d %v", resp.StatusCode, out)
	}
	waitFor(t, 5*time.Second, "replica removes deleted sticker", func() bool {
		r, o := doReq(t, "GET", B.url+"/api/v1/communities/"+fedCommunityID+"/assets", bobB, nil)
		return r.StatusCode == http.StatusOK && len(o["stickers"].([]any)) == 0
	})
}
