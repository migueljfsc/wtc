package model

import (
	"encoding/json"
	"fmt"
	"strings"
)

// ImageBump is one image-tag change found in a yaml file.
type ImageBump struct {
	File string `json:"file,omitempty"`
	Old  string `json:"old,omitempty"`
	New  string `json:"new"` // "" = the file changed, and what it sets can't be told
	// What the file says or else the rules say about it alone, as a change can touch
	// several places. A nil Env means they weren't asked, "" that they gave none.
	Env     *string `json:"env,omitempty"`
	Service string  `json:"service,omitempty"`
	// Image is the name next to the version, set only where it decides whether the
	// version counts: it has to be the service's.
	Image string `json:"image,omitempty"`
}

// bumpPayload is what a merged change's event keeps of its files.
type bumpPayload struct {
	ImageBumps []ImageBump `json:"image_bumps"`
}

// ImageBumps lists the image-tag changes that the event's payload carries.
func (e *Event) ImageBumps() []ImageBump {
	if !strings.Contains(e.Payload, `"image_bumps"`) {
		return nil
	}
	var p bumpPayload
	if err := json.Unmarshal([]byte(e.Payload), &p); err != nil {
		return nil // not a payload of ours
	}
	return p.ImageBumps
}

// SetImageBumps makes image-tag changes the event's payload, or empties it without any.
func (e *Event) SetImageBumps(bumps []ImageBump) error {
	if len(bumps) == 0 {
		e.Payload = ""
		return nil
	}
	b, err := json.Marshal(bumpPayload{bumps})
	if err != nil {
		return fmt.Errorf("encode bumps: %w", err)
	}
	e.Payload = string(b)
	return nil
}
