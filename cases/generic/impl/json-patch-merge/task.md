Implement `MergePatch(target, patch []byte) ([]byte, error)` in `merge.go` per RFC 7396:

1. If `patch` is not a JSON object, return `patch` (validated as JSON) directly.
2. If `target` is not a JSON object, treat `target` as `{}`.
3. For each key/value in `patch`:
   - If the value is `null`, delete the key from `target` if present.
   - Otherwise, recursively merge the value into `target[key]` (arrays and scalars replace the old value; nested objects merge recursively).
4. Return an error if either `target` or `patch` is invalid JSON.
5. Add unit tests covering nested objects, null deletion, array replacement, non-object patches, and invalid JSON.
