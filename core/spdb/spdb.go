package spdb

import (
	"time"

	coretask "github.com/mocachain/moca-storage-provider/core/task"
	storetypes "github.com/mocachain/moca-storage-provider/store/types"
	sptypes "github.com/mocachain/moca/v2/x/sp/types"
	storagetypes "github.com/mocachain/moca/v2/x/storage/types"
)

// SPDB contains all sp db operations
//
//go:generate mockgen -source=./spdb.go -destination=./spdb_mock.go -package=spdb
type SPDB interface {
	UploadObjectProgressDB
	GCObjectProgressDB
	SignatureDB
	TrafficDB
	SPInfoDB
	OffChainAuthKeyDB
	OffChainAuthKeyV2DB
	AuthNonceDB
	MigrateDB
	ExitRecoverDB
}

// AuthNonceDB stores nonce claims shared by all gateway instances.
type AuthNonceDB interface {
	// ClaimAuthNonce atomically claims an account/nonce pair until expiresAt.
	ClaimAuthNonce(account, nonce string, expiresAt time.Time) (bool, error)
	// DeleteExpiredAuthNonces removes nonce claims whose expiry is before expiredBefore.
	DeleteExpiredAuthNonces(expiredBefore time.Time) error
}

// UploadObjectProgressDB interface which records upload object related progress(includes foreground and background) and state.
type UploadObjectProgressDB interface {
	// InsertUploadProgress inserts a new upload object progress. A progress of an earlier upload of the object
	// is deleted first, with the pending integrity of the primary SP.
	InsertUploadProgress(object *storagetypes.ObjectInfo, isAgentUpload bool) error
	// DeleteUploadProgress deletes the upload object progress.
	DeleteUploadProgress(objectID uint64) error
	// UpdateUploadProgress updates the upload object progress state.
	UpdateUploadProgress(uploadMeta *UploadObjectMeta) error
	// GetUploadState queries the task state by object id.
	GetUploadState(objectID uint64) (storetypes.TaskState, string, error)
	// GetUploadProgress gets the upload object progress by object id.
	GetUploadProgress(objectID uint64) (*UploadObjectMeta, error)
	// GetUploadMetasToReplicate queries the latest upload_done/replicate_doing object to continue replicate.
	// It is only used in startup.
	GetUploadMetasToReplicate(limit int, timeout int64) ([]*UploadObjectMeta, error)
	// GetUploadMetasToSeal queries the latest replicate_done/seal_doing object to continue seal.
	// It is only used in startup.
	GetUploadMetasToSeal(limit int, timeout int64) ([]*UploadObjectMeta, error)
	// GetUploadMetasToReplicateByStartTS queries the upload_done/replicate_doing object to continue replicate.
	// It is used in task retry scheduler.
	GetUploadMetasToReplicateByStartTS(limit int, startTimeStamp int64) ([]*UploadObjectMeta, error)
	// GetUploadMetasToSealByStartTS queries the replicate_done/seal_doing object to continue seal.
	// It is used in task retry scheduler.
	GetUploadMetasToSealByStartTS(limit int, startTimeStamp int64) ([]*UploadObjectMeta, error)
	// GetUploadMetasToRejectUnsealByRangeTS queries the upload_done/replicate_doing object to reject.
	// It is used in task retry scheduler.
	GetUploadMetasToRejectUnsealByRangeTS(limit int, startTimeStamp int64, endTimeStamp int64) ([]*UploadObjectMeta, error)
	// InsertPutEvent inserts a new upload event progress.
	InsertPutEvent(task coretask.Task) error
}

// GCObjectProgressDB interface which records gc object related progress.
type GCObjectProgressDB interface {
	// InsertGCObjectProgress inserts a new gc object progress.
	InsertGCObjectProgress(gcMeta *GCObjectMeta) error
	// DeleteGCObjectProgress deletes the gc object progress.
	DeleteGCObjectProgress(taskKey string) error
	// UpdateGCObjectProgress updates the gc object progress.
	UpdateGCObjectProgress(gcMeta *GCObjectMeta) error
	// GetGCMetasToGC queries the latest gc meta to continue gc.
	// It is only used in startup.
	GetGCMetasToGC(limit int) ([]*GCObjectMeta, error)
	// SetGCObjectBlockHeight saves the block height after the last block range that was handed out to gc.
	SetGCObjectBlockHeight(blockHeight uint64) error
	// GetGCObjectBlockHeight returns the saved block height, or 0 if none is saved.
	GetGCObjectBlockHeight() (uint64, error)
}

// SignatureDB abstract object integrity interface.
type SignatureDB interface {
	/*
		Object Signature is used to get challenge info.
	*/
	// GetObjectIntegrity gets integrity meta info by object id and redundancy index.
	GetObjectIntegrity(objectID uint64, redundancyIndex int32) (*IntegrityMeta, error)
	// SetObjectIntegrity sets(maybe overwrite) integrity hash info to db.
	SetObjectIntegrity(integrity *IntegrityMeta) error
	// DeleteObjectIntegrity deletes the integrity hash of the redundancy index, or of AllRedundancyIndexes.
	DeleteObjectIntegrity(objectID uint64, redundancyIndex int32) error
	// UpdateIntegrityMeta update both piece checksum and integrity
	UpdateIntegrityMeta(integrity *IntegrityMeta) error
	// ListIntegrityMetaByObjectIDRange list integrity meta in range
	ListIntegrityMetaByObjectIDRange(startObjectID int64, endObjectID int64, includePrivate bool) ([]*IntegrityMeta, error)

	/*
		Piece Signature is used to help replicate object's piece data to secondary sps, which is temporary.
	*/
	// SetReplicatePieceChecksum sets(maybe overwrite) the piece hash.
	SetReplicatePieceChecksum(objectID uint64, segmentIdx uint32, redundancyIdx int32, checksum []byte, version int64) error
	// GetReplicatePieceChecksum gets a piece hash and the version of the object that the piece belongs to.
	GetReplicatePieceChecksum(objectID uint64, segmentIdx uint32, redundancyIdx int32) (checksum []byte, version int64, err error)
	// GetAllReplicatePieceChecksum gets all piece hashes.
	GetAllReplicatePieceChecksum(objectID uint64, redundancyIdx int32, pieceCount uint32) ([][]byte, error)
	// GetAllReplicatePieceChecksumOptimized gets all piece hashes of the version of the object, in segment order.
	GetAllReplicatePieceChecksumOptimized(objectID uint64, redundancyIdx int32, version int64, pieceCount uint32) ([][]byte, error)
	// ListReplicatePieceSegments lists the segments that have a piece hash of the version of the object, in order.
	ListReplicatePieceSegments(objectID uint64, redundancyIdx int32, version int64) ([]uint32, error)
	// DeleteReplicatePieceChecksum deletes piece hashes.
	DeleteReplicatePieceChecksum(objectID uint64, segmentIdx uint32, redundancyIdx int32) (err error)
	// DeleteAllReplicatePieceChecksum deletes all piece hashes.
	DeleteAllReplicatePieceChecksum(objectID uint64, redundancyIdx int32, pieceCount uint32) error
	// DeleteReplicatePieceChecksumsByObjectID deletes all piece hashes for a given object, called by primary SP to clear delegated upload object meta.
	DeleteReplicatePieceChecksumsByObjectID(objectID uint64) error
	// DeleteAllReplicatePieceChecksumOptimized deletes all piece hashes.
	DeleteAllReplicatePieceChecksumOptimized(objectID uint64, redundancyIdx int32) error
	// ListReplicatePieceChecksumByObjectIDRange list replicate piece checksum in range
	ListReplicatePieceChecksumByObjectIDRange(startObjectID int64, endObjectID int64) ([]*GCPieceMeta, error)

	/*
	  Used for Object Update, the ShadowObjectIntegrity is used for temporally storing used updated object meta;
	  it will be clean when the object is re-sealed
	*/
	// GetShadowObjectIntegrity gets the shadow object integrity meta info by object id and redundancy index.
	GetShadowObjectIntegrity(objectID uint64, redundancyIndex int32) (*ShadowIntegrityMeta, error)
	// DeleteShadowObjectIntegrity deletes the shadow integrity hash if it is of the version.
	DeleteShadowObjectIntegrity(objectID uint64, redundancyIndex int32, version int64) error
	// ListShadowIntegrityMeta lists the shadow integrity metas that follow the object id and redundancy index, in
	// that order and with the default limit.
	ListShadowIntegrityMeta(afterObjectID uint64, afterRedundancyIndex int32) ([]*ShadowIntegrityMeta, error)
	// PromoteShadowObjectIntegrity makes the shadow integrity meta info of the version the integrity meta info of
	// the object, and records the version before it as an old version. Without a shadow integrity meta info of the
	// version it does nothing. If the SP has the integrity meta info of a later version, that one stays, and the
	// version of the shadow integrity meta info is recorded as an old version.
	PromoteShadowObjectIntegrity(objectID uint64, redundancyIndex int32, version int64) error

	/*
	  An old version is a version of an object that a sealed update replaced, and whose pieces the SP still stores.
	*/
	// ListOldVersion lists the old versions that follow the id and were replaced at the time or earlier, in the
	// order of their ids and up to the limit.
	ListOldVersion(afterID uint64, replacedAt int64, limit int) ([]*OldVersion, error)
	// GetOldVersion gets the record of an old version.
	GetOldVersion(objectID uint64, redundancyIndex int32, version int64) (*OldVersion, error)
	// DeleteOldVersion deletes the record of an old version.
	DeleteOldVersion(objectID uint64, redundancyIndex int32, version int64) error

	/*
	  Pending integrity is the integrity of an upload that is not sealed yet. It is the ShadowObjectIntegrity for an
	  object that is being updated, and the object integrity otherwise.
	*/
	// SetPendingIntegrity sets the integrity meta info of the upload of the object. For an update, the one of an
	// earlier update that it replaces is recorded as an old version, and the one of a later update stays, with an
	// error.
	SetPendingIntegrity(object *storagetypes.ObjectInfo, integrity *IntegrityMeta) error
	// GetPendingIntegrity gets the integrity meta info of the upload of the object by redundancy index.
	GetPendingIntegrity(object *storagetypes.ObjectInfo, redundancyIndex int32) (*IntegrityMeta, error)
	// AppendPendingPieceChecksum appends to the PieceChecksumList of the upload of the object, or creates it.
	AppendPendingPieceChecksum(object *storagetypes.ObjectInfo, redundancyIndex int32, checksum []byte, dataLength uint64) error
	// GetSealedIntegrity gets the integrity meta info of the sealed object: the one whose piece checksums make the
	// integrity checksum that the object has on chain. If only the shadow integrity meta info of the sealed version
	// does, it becomes the one of the object.
	GetSealedIntegrity(object *storagetypes.ObjectInfo, redundancyIndex int32) (*IntegrityMeta, error)
	// SetSealedIntegrity makes the integrity meta info of the sealed version the one of the object, and records those
	// of earlier versions that it replaces as old versions. If the SP has the one of a later version, that one stays,
	// and the given version is recorded as an old version.
	SetSealedIntegrity(integrity *IntegrityMeta) error
	// DropPendingIntegrity deletes the integrity meta info of the upload of the object.
	DropPendingIntegrity(object *storagetypes.ObjectInfo, redundancyIndex int32) error
	// SetPendingIntegrityChecksum sets the integrity checksum of the upload of the object.
	SetPendingIntegrityChecksum(object *storagetypes.ObjectInfo, redundancyIndex int32, integrityChecksum []byte) error
}

// TrafficDB defines a series of traffic interfaces.
type TrafficDB interface {
	// CheckQuotaAndAddReadRecord get the traffic info from db, update the quota meta and check
	// whether the added traffic record exceeds the quota, if it exceeds the quota,
	// it will return error, Otherwise, add a record and return nil.
	CheckQuotaAndAddReadRecord(record *ReadRecord, quota *BucketQuota) error
	// InitBucketTraffic init the traffic info
	InitBucketTraffic(record *ReadRecord, quota *BucketQuota) error
	// GetBucketTraffic return bucket traffic info,
	// notice maybe return (nil, nil) while there is no bucket traffic.
	GetBucketTraffic(bucketID uint64, yearMonth string) (*BucketTraffic, error)
	// ListBucketTraffic return bucket traffic info,
	ListBucketTraffic(yearMonth string, offset, limit int) (traffics []*BucketTraffic, err error)
	// GetBucketTrafficCount return bucket traffic count,
	GetBucketTrafficCount(yearMonth string) (count int64, err error)
	// UpdateExtraQuota update the read consumed quota and free consumed quota in traffic db with the extra quota
	UpdateExtraQuota(bucketID, extraQuota uint64, yearMonth string) error
	// GetLatestBucketTraffic return latest bucket traffic info
	GetLatestBucketTraffic(bucketID uint64) (*BucketTraffic, error)
	// UpdateBucketTraffic update bucket traffic info
	UpdateBucketTraffic(bucketID uint64, update *BucketTraffic) (err error)
	// GetReadRecord return record list by time range.
	GetReadRecord(timeRange *TrafficTimeRange) ([]*ReadRecord, error)
	// GetBucketReadRecord return bucket record list by time range.
	GetBucketReadRecord(bucketID uint64, timeRange *TrafficTimeRange) ([]*ReadRecord, error)
	// GetObjectReadRecord return object record list by time range.
	GetObjectReadRecord(objectID uint64, timeRange *TrafficTimeRange) ([]*ReadRecord, error)
	// GetUserReadRecord return user record list by time range.
	GetUserReadRecord(userAddress string, timeRange *TrafficTimeRange) ([]*ReadRecord, error)

	// DeleteExpiredReadRecord delete all read record before ts with limit
	DeleteExpiredReadRecord(ts, limit uint64) (err error)
	// DeleteExpiredBucketTraffic delete all bucket traffic before yearMonth, when large dataset
	DeleteExpiredBucketTraffic(yearMonth string) (err error)
}

// SPInfoDB defines a series of sp interfaces.
type SPInfoDB interface {
	// UpdateAllSp update all sp info, delete old sp info.
	UpdateAllSp(spList []*sptypes.StorageProvider) error
	// FetchAllSp if status is nil return all sp info; otherwise return sp info by status.
	FetchAllSp(status ...sptypes.Status) ([]*sptypes.StorageProvider, error)
	// FetchAllSpWithoutOwnSp if status is nil return all sp info without own sp;
	// otherwise return sp info by status without own sp.
	FetchAllSpWithoutOwnSp(status ...sptypes.Status) ([]*sptypes.StorageProvider, error)
	// GetSpByAddress return sp info by address and addressType.
	GetSpByAddress(address string, addressType SpAddressType) (*sptypes.StorageProvider, error)
	// GetSpByEndpoint return sp info by endpoint.
	GetSpByEndpoint(endpoint string) (*sptypes.StorageProvider, error)
	// GetSpByID return sp info by id.
	GetSpByID(id uint32) (*sptypes.StorageProvider, error)
	// GetOwnSpInfo return own sp info.
	GetOwnSpInfo() (*sptypes.StorageProvider, error)
	// SetOwnSpInfo set(maybe overwrite) own sp info.
	SetOwnSpInfo(sp *sptypes.StorageProvider) error
}

// OffChainAuthKeyDB interface.
type OffChainAuthKeyDB interface {
	GetAuthKey(userAddress string, domain string) (*OffChainAuthKey, error)
	UpdateAuthKey(userAddress string, domain string, oldNonce int32, newNonce int32, newPublicKey string, newExpiryDate time.Time) error
	InsertAuthKey(newRecord *OffChainAuthKey) error
}

// OffChainAuthKeyV2DB interface.
type OffChainAuthKeyV2DB interface {
	GetAuthKeyV2(userAddress string, domain string, publicKey string) (*OffChainAuthKeyV2, error)
	InsertAuthKeyV2(newRecord *OffChainAuthKeyV2) error
	ClearExpiredOffChainAuthKeys() error
	ListAuthKeysV2(userAddress string, domain string) ([]string, error)
	DeleteAuthKeysV2(userAddress string, domain string, publicKey []string) (bool, error)
}

// MigrateDB is used to support sp exit and bucket migrate.
type MigrateDB interface {
	// UpdateSPExitSubscribeProgress includes insert and update.
	UpdateSPExitSubscribeProgress(blockHeight uint64) error
	// QuerySPExitSubscribeProgress returns blockHeight which is called at startup.
	QuerySPExitSubscribeProgress() (uint64, error)
	// UpdateSwapOutSubscribeProgress includes insert and update.
	UpdateSwapOutSubscribeProgress(blockHeight uint64) error
	// QuerySwapOutSubscribeProgress returns blockHeight which is called at startup.
	QuerySwapOutSubscribeProgress() (uint64, error)
	// UpdateBucketMigrateSubscribeProgress includes insert and update.
	UpdateBucketMigrateSubscribeProgress(blockHeight uint64) error
	// UpdateBucketMigrateGCSubscribeProgress includes insert and update.
	UpdateBucketMigrateGCSubscribeProgress(blockHeight uint64) error
	// QueryBucketMigrateSubscribeProgress returns blockHeight which is called at startup.
	QueryBucketMigrateSubscribeProgress() (uint64, error)
	// QueryBucketMigrateGCSubscribeProgress returns blockHeight which is called at startup.
	QueryBucketMigrateGCSubscribeProgress() (uint64, error)

	// InsertSwapOutUnit is used to insert a swap out unit.
	InsertSwapOutUnit(meta *SwapOutMeta) error
	// UpdateSwapOutUnitCompletedGVGList is used to record dest swap out progress, manager restart can load it.
	UpdateSwapOutUnitCompletedGVGList(swapOutKey string, completedGVGList []uint32) error
	// ListDestSPSwapOutUnits is used to rebuild swap out plan at startup.
	ListDestSPSwapOutUnits() ([]*SwapOutMeta, error)

	// InsertMigrateGVGUnit inserts a new gvg migrate unit.
	InsertMigrateGVGUnit(meta *MigrateGVGUnitMeta) error
	// DeleteMigrateGVGUnit deletes the gvg migrate unit.
	DeleteMigrateGVGUnit(meta *MigrateGVGUnitMeta) error
	// UpdateMigrateGVGUnitStatus updates gvg unit status.
	UpdateMigrateGVGUnitStatus(migrateKey string, migrateStatus int) error
	// UpdateMigrateGVGUnitLastMigrateObjectID updates gvg unit LastMigrateObjectID.
	UpdateMigrateGVGUnitLastMigrateObjectID(migrateKey string, lastMigrateObjectID uint64) error
	// UpdateMigrateGVGRetryCount updates gvg unit retry time
	UpdateMigrateGVGRetryCount(migrateKey string, retryTime int) error
	// UpdateMigrateGVGProgress updates the last migrated object of the gvg unit together with the size migrated up to it.
	UpdateMigrateGVGProgress(migrateKey string, lastMigratedObjectID, migratedBytes uint64) error
	// QueryMigrateGVGUnit returns the gvg migrate unit info.
	QueryMigrateGVGUnit(migrateKey string) (*MigrateGVGUnitMeta, error)
	// ListMigrateGVGUnitsByBucketID is used to load at dest sp startup(bucket migrate).
	ListMigrateGVGUnitsByBucketID(bucketID uint64) ([]*MigrateGVGUnitMeta, error)
	// DeleteMigrateGVGUnitsByBucketID is used to delete migrate gvg units at bucket migrate
	DeleteMigrateGVGUnitsByBucketID(bucketID uint64) error

	// StartBucketMigration replaces the MigrateBucketProgress of a bucket by the one of a migration that started at the
	// block, which becomes its SubscribedBlockHeight.
	StartBucketMigration(bucketID uint64, block uint64, migrateState int) error
	// UpdateBucketMigrationProgress update MigrateBucketProgress migrate state.
	UpdateBucketMigrationProgress(bucketID uint64, migrateState int) error
	// PreDeductBucketMigrationQuota deducts the quota that a migration of a bucket away from this sp needs, as
	// CheckQuotaAndAddReadRecord does for the read record, and saves it in MigrateBucketProgress as the open
	// pre-deduction of that migration, in one transaction. The served bytes start from zero. If the migration has or had its
	// pre-deduction it changes nothing and returns false. An open pre-deduction of another migration is closed first, as
	// RecoupBucketMigrationQuota does. After the pre-deduction of a later migration of the bucket it returns an error.
	PreDeductBucketMigrationQuota(migration BucketMigration, record *ReadRecord, quota *BucketQuota) (bool, error)
	// AddBucketMigrationServedBytes adds to the served bytes of the migration. It returns false and changes nothing if the
	// migration has no open pre-deduction. An open pre-deduction that names no migration becomes the one of the migration.
	// Without the sp or the StartBlock of the migration it returns an error.
	AddBucketMigrationServedBytes(migration BucketMigration, servedBytes uint64) (bool, error)
	// RecoupBucketMigrationQuota gives the pre-deducted quota of a bucket migration that was not served back to the
	// traffic of the bucket and saves it as RecoupQuota with the finished state in MigrateBucketProgress, in one
	// transaction. In a later month than the one of the deduction, only free quota goes back, at most what the bucket has
	// consumed of it in the month of the deduction. It returns the quota that went back, and changes nothing unless the
	// migration has an open pre-deduction. Without a StartBlock, that is the open one of any migration to the sp.
	RecoupBucketMigrationQuota(migration BucketMigration) (uint64, error)
	// StartBucketMigrationGC saves that the gc of a bucket that has moved away from this sp has started. It returns
	// false and changes nothing while the bucket has a migration to this sp that has not ended. completedBlock is the block
	// in which the bucket moved away. If a later migration away from this sp has or had a pre-deduction, it returns an
	// error.
	StartBucketMigrationGC(bucketID, completedBlock uint64) (bool, error)
	// UpdateBucketMigrationGCProgress updates the gc progress of a bucket whose gc has started and is not finished. It
	// changes nothing in any other state.
	UpdateBucketMigrationGCProgress(progressMeta MigrateBucketProgressMeta) error
	// UpdateBucketMigrationMigratingProgress update bucket migration migrating progress
	UpdateBucketMigrationMigratingProgress(bucketID uint64, gvgUnits uint32, gvgUnitsFinished uint32) error
	// QueryMigrateBucketState returns the migrate state.
	QueryMigrateBucketState(bucketID uint64) (int, error)
	// QueryMigrateBucketProgress returns the migration progress.
	QueryMigrateBucketProgress(bucketID uint64) (*MigrateBucketProgressMeta, error)
	// ListBucketMigrationToConfirm returns the migrate bucket id to be confirmed.
	ListBucketMigrationToConfirm(migrationStates []int) ([]*MigrateBucketProgressMeta, error)
	// DeleteMigrateBucket delete the bucket migrate status
	DeleteMigrateBucket(bucketID uint64) error
}

// ExitRecoverDB is used to support sp exit and recover resource.
type ExitRecoverDB interface {
	// GetRecoverGVGStats return recover gvg stats
	GetRecoverGVGStats(gvgID uint32) (*RecoverGVGStats, error)
	// BatchGetRecoverGVGStats return recover gvg stats list
	BatchGetRecoverGVGStats(gvgID []uint32) ([]*RecoverGVGStats, error)
	// SetRecoverGVGStats insert a recover gvg stats unit
	SetRecoverGVGStats(stats []*RecoverGVGStats) error
	// UpdateRecoverGVGStats update recover gvg stats
	UpdateRecoverGVGStats(stats *RecoverGVGStats) (err error)
	// DeleteRecoverGVGStats delete recover gvg stats
	DeleteRecoverGVGStats(gvgID uint32) (err error)
	// ListRecoverGVGStats return all recover gvg stats
	ListRecoverGVGStats() ([]*RecoverGVGStats, error)

	// InsertRecoverFailedObject inserts a new failed object unit.
	InsertRecoverFailedObject(object *RecoverFailedObject) error
	// UpdateRecoverFailedObject update failed object unit
	UpdateRecoverFailedObject(object *RecoverFailedObject) (err error)
	// DeleteRecoverFailedObject delete failed object unit
	DeleteRecoverFailedObject(objectID uint64) (err error)
	// DeleteRecoverFailedObjectsByGVG delete the failed object units of the gvg
	DeleteRecoverFailedObjectsByGVG(gvgID uint32) (err error)
	// GetRecoverFailedObject return the failed object.
	GetRecoverFailedObject(objectID uint64) (*RecoverFailedObject, error)
	// GetRecoverFailedObjects return the failed objects of the gvgs by retry time
	GetRecoverFailedObjects(gvgIDs []uint32, retry, limit uint32) ([]*RecoverFailedObject, error)
	// GetRecoverFailedObjectsByRetryTime return the failed object by retry time
	GetRecoverFailedObjectsByRetryTime(retry uint32) ([]*RecoverFailedObject, error)
	// CountRecoverFailedObject return the failed object total count
	CountRecoverFailedObject() (int64, error)
}
