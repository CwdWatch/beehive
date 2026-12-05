package types

func (v *StreamingBehavior) UnmarshalJSON(raw []byte) error {
	value, err := decodeWireEnum(raw, "steer", "followUp")
	*v = StreamingBehavior(value)
	return err
}
func (v StreamingBehavior) MarshalJSON() ([]byte, error) {
	return encodeWireEnum(string(v), "steer", "followUp")
}
func (v *DaemonSessionLifecycle) UnmarshalJSON(raw []byte) error {
	value, err := decodeWireEnum(raw, "resident", "client_owned")
	*v = DaemonSessionLifecycle(value)
	return err
}
func (v DaemonSessionLifecycle) MarshalJSON() ([]byte, error) {
	return encodeWireEnum(string(v), "resident", "client_owned")
}
func (v *CycleDirection) UnmarshalJSON(raw []byte) error {
	value, err := decodeWireEnum(raw, "forward", "backward")
	*v = CycleDirection(value)
	return err
}
func (v CycleDirection) MarshalJSON() ([]byte, error) {
	return encodeWireEnum(string(v), "forward", "backward")
}
func (v *ForkPosition) UnmarshalJSON(raw []byte) error {
	value, err := decodeWireEnum(raw, "before", "at")
	*v = ForkPosition(value)
	return err
}
func (v ForkPosition) MarshalJSON() ([]byte, error) { return encodeWireEnum(string(v), "before", "at") }
