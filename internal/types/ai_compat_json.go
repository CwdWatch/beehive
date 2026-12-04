package types

import "encoding/json"

func (c ModelCompat) MarshalJSON() ([]byte, error)  { return json.Marshal(c.Raw) }
func (c *ModelCompat) UnmarshalJSON(b []byte) error { return json.Unmarshal(b, &c.Raw) }
