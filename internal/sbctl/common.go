// Package sbctl assembles the controller runtime and CLI entrypoints.
package sbctl

import (
	"os"
	"sbctl/internal/kernel"
	"time"
	_ "time/tzdata"
)

type M = kernel.M
type Fault = kernel.Fault
type DecimalBytes = kernel.DecimalBytes

const MaxDocument = kernel.MaxDocument
const Version = "0.36.1"

func fail(code, message string, status ...int)            { kernel.Fail(code, message, status...) }
func check(err error)                                     { kernel.Check(err) }
func Attempt(fn func()) error                             { return kernel.Attempt(fn) }
func PublicFault(err error) *Fault                        { return kernel.PublicFault(err) }
func now() string                                         { return kernel.Now() }
func timestamp() float64                                  { return kernel.Timestamp() }
func random(n int) []byte                                 { return kernel.Random(n) }
func identifier(prefix string) string                     { return kernel.Identifier(prefix) }
func hash(b []byte) string                                { return kernel.Hash(b) }
func canonical(v any) []byte                              { return kernel.Canonical(v) }
func prettyJSON(v any) []byte                             { return kernel.PrettyJSON(v) }
func digest(v any) string                                 { return kernel.Digest(v) }
func decode(data []byte, target any)                      { kernel.Decode(data, target) }
func decodeTrusted(data []byte, target any)               { kernel.DecodeTrusted(data, target) }
func objectTrusted(data []byte) M                         { return kernel.ObjectTrusted(data) }
func decodeLimited(data []byte, target any, limit int)    { kernel.DecodeLimited(data, target, limit) }
func object(data []byte) M                                { return kernel.Object(data) }
func read(path string) []byte                             { return kernel.Read(path) }
func readLimited(path string, limit int) []byte           { return kernel.ReadLimited(path, limit) }
func atomicWriteNoDirSync(p string, d []byte, m os.FileMode) { kernel.AtomicWriteNoDirSync(p, d, m) }
func syncDir(dir string)                                  { kernel.SyncDir(dir) }
func atomicWrite(path string, data []byte, m os.FileMode) { kernel.AtomicWrite(path, data, m) }
func fileLock(path string, timeout time.Duration) func()  { return kernel.FileLock(path, timeout) }
func sharedFileLock(path string) func()                   { return kernel.SharedFileLock(path) }
func tryExclusiveFileLock(path string) (func(), bool)     { return kernel.TryExclusiveFileLock(path) }
func exists(path string) bool                             { return kernel.Exists(path) }
func inode(info os.FileInfo) uint64                       { return kernel.FileInode("", info) }
func fileInode(path string, info os.FileInfo) uint64      { return kernel.FileInode(path, info) }
func str(v any) string                                    { return kernel.Str(v) }
func integer(v any) int64                                 { return kernel.Integer(v) }
func boolean(v any) bool                                  { return kernel.Boolean(v) }
func mapping(v any) M                                     { return kernel.Mapping(v) }
func array(v any) []any                                   { return kernel.Array(v) }
func stringsOf(v any) []string                            { return kernel.StringsOf(v) }
func pick(m M, keys ...string) M                          { return kernel.Pick(m, keys...) }
func merge(a M, b M) M                                    { return kernel.Merge(a, b) }
func without(m M, keys ...string) M                       { return kernel.Without(m, keys...) }
func contains(a []string, s string) bool                  { return kernel.Contains(a, s) }
func counter(v any) int64                                 { return kernel.Counter(v) }
func stamp(s string) time.Time                            { return kernel.Stamp(s) }
