package redis

type access uint8

const (
	modifies access = iota
	reads
	bindsConnection
)

const (
	configuration  = "CONFIG"
	dump           = "DUMP"
	exec           = "EXEC"
	get            = "GET"
	help           = "HELP"
	hashMembers    = "HGETALL"
	info           = "INFO"
	memory         = "MEMORY"
	ping           = "PING"
	selectDatabase = "SELECT"
	serverTime     = "TIME"
	ttl            = "TTL"
	typeOf         = "TYPE"
)

type rules map[string]rule

type rule struct {
	access      access
	subcommands rules
	layout      layout
	redacted    func(command) layout
	sentAs      string
}

// commandRules is the whole command vocabulary; a command it does not list is a write with a self-describing reply.
// PFCOUNT is left out on purpose: it may rewrite the cached cardinality, and Redis flags it as a write.
var commandRules = rules{
	get:           {access: reads},
	"MGET":        {access: reads},
	"GETRANGE":    {access: reads},
	"STRLEN":      {access: reads},
	"EXISTS":      {access: reads},
	typeOf:        {access: reads},
	ttl:           {access: reads},
	"PTTL":        {access: reads},
	"EXPIRETIME":  {access: reads},
	"PEXPIRETIME": {access: reads},
	"KEYS":        {access: reads},
	"SCAN":        {access: reads},
	"RANDOMKEY":   {access: reads},
	"DBSIZE":      {access: reads},

	"HGET":       {access: reads, redacted: hashField},
	hashMembers:  {access: reads, layout: (*writer).members},
	"HMGET":      {access: reads, redacted: hashFields},
	"HKEYS":      {access: reads},
	"HVALS":      {access: reads, sentAs: hashMembers, redacted: always((*writer).memberValues)},
	"HLEN":       {access: reads},
	"HSCAN":      {access: reads, redacted: scannedHash},
	"HEXISTS":    {access: reads},
	"HSTRLEN":    {access: reads},
	"HRANDFIELD": {access: reads, redacted: randomFields},

	"LRANGE": {access: reads},
	"LLEN":   {access: reads},
	"LINDEX": {access: reads},
	"LPOS":   {access: reads},

	"SMEMBERS":    {access: reads},
	"SISMEMBER":   {access: reads},
	"SMISMEMBER":  {access: reads},
	"SCARD":       {access: reads},
	"SRANDMEMBER": {access: reads},
	"SSCAN":       {access: reads},
	"SINTER":      {access: reads},
	"SUNION":      {access: reads},
	"SDIFF":       {access: reads},
	"SINTERCARD":  {access: reads},

	"ZRANGE":           {access: reads},
	"ZRANGEBYSCORE":    {access: reads},
	"ZRANGEBYLEX":      {access: reads},
	"ZREVRANGE":        {access: reads},
	"ZREVRANGEBYSCORE": {access: reads},
	"ZREVRANGEBYLEX":   {access: reads},
	"ZCARD":            {access: reads},
	"ZCOUNT":           {access: reads},
	"ZLEXCOUNT":        {access: reads},
	"ZSCORE":           {access: reads},
	"ZMSCORE":          {access: reads},
	"ZRANK":            {access: reads},
	"ZREVRANK":         {access: reads},
	"ZSCAN":            {access: reads},
	"ZRANDMEMBER":      {access: reads},
	"ZDIFF":            {access: reads},
	"ZINTER":           {access: reads},
	"ZUNION":           {access: reads},
	"ZINTERCARD":       {access: reads},

	"XRANGE":    {access: reads, redacted: always((*writer).streams)},
	"XREVRANGE": {access: reads, redacted: always((*writer).streams)},
	"XLEN":      {access: reads},
	"XREAD":     {access: reads, redacted: always((*writer).streams)},
	"XINFO":     {access: reads, redacted: always((*writer).streams)},
	"XPENDING":  {access: reads},

	"BITCOUNT":    {access: reads},
	"BITPOS":      {access: reads},
	"GETBIT":      {access: reads},
	"BITFIELD_RO": {access: reads},

	"GEOPOS":               {access: reads},
	"GEODIST":              {access: reads},
	"GEOHASH":              {access: reads},
	"GEOSEARCH":            {access: reads},
	"GEORADIUS_RO":         {access: reads},
	"GEORADIUSBYMEMBER_RO": {access: reads},

	"SORT_RO":    {access: reads, redacted: sorted},
	"EVAL_RO":    {access: reads},
	"EVALSHA_RO": {access: reads},
	"FCALL_RO":   {access: reads},

	"OBJECT":   {access: reads},
	info:       {access: reads},
	ping:       {access: reads},
	"ECHO":     {access: reads},
	serverTime: {access: reads},
	"COMMAND":  {access: reads},
	dump:       {access: reads},
	"TOUCH":    {access: reads},
	"LCS":      {access: reads},

	configuration: {subcommands: rules{
		get:  {access: reads, layout: (*writer).members},
		help: {access: reads},
	}},
	memory: {subcommands: rules{
		"USAGE":        {access: reads},
		"STATS":        {access: reads},
		"DOCTOR":       {access: reads},
		"MALLOC-STATS": {access: reads},
		help:           {access: reads},
	}},

	"HINCRBY":        {redacted: hashField},
	"HINCRBYFLOAT":   {redacted: hashField},
	"HGETDEL":        {redacted: listedFields},
	"HGETEX":         {redacted: listedFields},
	"SORT":           {redacted: sorted},
	"XREADGROUP":     {redacted: always((*writer).streams)},
	"XCLAIM":         {redacted: always((*writer).streams)},
	"XAUTOCLAIM":     {redacted: always((*writer).streams)},
	"JSON.GET":       {redacted: jsonPaths},
	"JSON.ARRPOP":    {redacted: jsonPaths},
	"JSON.NUMINCRBY": {redacted: jsonPaths},
	"JSON.NUMMULTBY": {redacted: jsonPaths},
	"JSON.MGET":      {redacted: jsonLastPath},

	selectDatabase: {access: bindsConnection},
	"MULTI":        {access: bindsConnection},
	exec:           {access: bindsConnection},
	"DISCARD":      {access: bindsConnection},
	"WATCH":        {access: bindsConnection},
	"UNWATCH":      {access: bindsConnection},
	"SUBSCRIBE":    {access: bindsConnection},
	"PSUBSCRIBE":   {access: bindsConnection},
	"SSUBSCRIBE":   {access: bindsConnection},
	"UNSUBSCRIBE":  {access: bindsConnection},
	"PUNSUBSCRIBE": {access: bindsConnection},
	"SUNSUBSCRIBE": {access: bindsConnection},
	"MONITOR":      {access: bindsConnection},
	"RESET":        {access: bindsConnection},
	"QUIT":         {access: bindsConnection},
	"HELLO":        {access: bindsConnection},
	"AUTH":         {access: bindsConnection},
	"READONLY":     {access: bindsConnection},
	"READWRITE":    {access: bindsConnection},
	"ASKING":       {access: bindsConnection},
	"SYNC":         {access: bindsConnection},
	"PSYNC":        {access: bindsConnection},
	"REPLCONF":     {access: bindsConnection},
	"HIMPORT":      {access: bindsConnection},
	"CLIENT": {subcommands: rules{
		"REPLY":               {access: bindsConnection},
		"TRACKING":            {access: bindsConnection},
		"CACHING":             {access: bindsConnection},
		"NO-EVICT":            {access: bindsConnection},
		"NO-TOUCH":            {access: bindsConnection},
		"SETNAME":             {access: bindsConnection},
		"SETINFO":             {access: bindsConnection},
		"MAINT_NOTIFICATIONS": {access: bindsConnection},
		"CAPA":                {access: bindsConnection},
		"IMPORT-SOURCE":       {access: bindsConnection},
	}},
	"SCRIPT": {subcommands: rules{
		"DEBUG": {access: bindsConnection},
	}},
}
