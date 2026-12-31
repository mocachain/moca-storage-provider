package metadata

import (
	"context"
	"math/big"
	"strings"
	"testing"

	"github.com/forbole/juno/v4/common"
	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"
	"gorm.io/gorm"

	"github.com/mocachain/moca-storage-provider/modular/metadata/types"
	"github.com/mocachain/moca-storage-provider/store/bsdb"
)

func TestMetadataModular_GfSpListObjectsByBucketName_Success(t *testing.T) {
	a := setup(t)
	ctrl := gomock.NewController(t)
	m := bsdb.NewMockBSDB(ctrl)
	a.baseApp.SetGfBsDB(m)
	// the listing resolves the bucket owner to decide whether private objects
	// belong in the response
	m.EXPECT().GetBucketByName(gomock.Any(), gomock.Any()).Return(nil, nil).AnyTimes()
	m.EXPECT().ListObjectsByBucketName(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(string, string, string, string, int, bool, bool) ([]*bsdb.ListObjectsResult, error) {
			return []*bsdb.ListObjectsResult{&bsdb.ListObjectsResult{
				PathName:   "/folder1",
				ResultType: "Object",
				Object: &bsdb.Object{
					ID:                  1,
					Creator:             common.HexToAddress("0xe978A9160BC061f602fa083e9C68539C549A421D"),
					Operator:            common.HexToAddress("0xe978A9160BC061f602fa083e9C68539C549A421D"),
					Owner:               common.HexToAddress("0xe978A9160BC061f602fa083e9C68539C549A421D"),
					LocalVirtualGroupId: 0,
					BucketName:          "barry",
					ObjectName:          "",
					ObjectID:            common.HexToHash("1"),
					BucketID:            common.HexToHash("1"),
					PayloadSize:         0,
					Visibility:          "",
					ContentType:         "",
					CreateAt:            0,
					CreateTime:          0,
					ObjectStatus:        "",
					RedundancyType:      "",
					SourceType:          "",
					Checksums:           nil,
					LockedBalance:       common.HexToHash("1"),
					Removed:             false,
					UpdateTime:          0,
					UpdateAt:            0,
					DeleteAt:            0,
					DeleteReason:        "",
					CreateTxHash:        common.HexToHash("1"),
					UpdateTxHash:        common.HexToHash("1"),
					SealTxHash:          common.HexToHash("1"),
				},
			}}, nil
		},
	).Times(1)
	objects, err := a.GfSpListObjectsByBucketName(context.Background(), &types.GfSpListObjectsByBucketNameRequest{
		BucketName:        "barry",
		AccountId:         "0xe978A9160BC061f602fa083e9C68539C549A421D",
		MaxKeys:           0,
		StartAfter:        "test",
		ContinuationToken: "",
		Delimiter:         "/",
		Prefix:            "/folder1",
		IncludeRemoved:    false,
	})
	assert.Nil(t, err)
	assert.Equal(t, "barry", objects.Objects[0].ObjectInfo.BucketName)
}

func TestMetadataModular_GfSpListObjectsByBucketName_Success2(t *testing.T) {
	a := setup(t)
	ctrl := gomock.NewController(t)
	m := bsdb.NewMockBSDB(ctrl)
	a.baseApp.SetGfBsDB(m)
	// the listing resolves the bucket owner to decide whether private objects
	// belong in the response
	m.EXPECT().GetBucketByName(gomock.Any(), gomock.Any()).Return(nil, nil).AnyTimes()
	m.EXPECT().ListObjectsByBucketName(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(string, string, string, string, int, bool, bool) ([]*bsdb.ListObjectsResult, error) {
			return []*bsdb.ListObjectsResult{&bsdb.ListObjectsResult{
				PathName:   "/folder1",
				ResultType: "Object",
				Object: &bsdb.Object{
					ID:                  1,
					Creator:             common.HexToAddress("0xe978A9160BC061f602fa083e9C68539C549A421D"),
					Operator:            common.HexToAddress("0xe978A9160BC061f602fa083e9C68539C549A421D"),
					Owner:               common.HexToAddress("0xe978A9160BC061f602fa083e9C68539C549A421D"),
					LocalVirtualGroupId: 0,
					BucketName:          "barry",
					ObjectName:          "",
					ObjectID:            common.HexToHash("1"),
					BucketID:            common.HexToHash("1"),
					PayloadSize:         0,
					Visibility:          "",
					ContentType:         "",
					CreateAt:            0,
					CreateTime:          0,
					ObjectStatus:        "",
					RedundancyType:      "",
					SourceType:          "",
					Checksums:           nil,
					LockedBalance:       common.HexToHash("1"),
					Removed:             false,
					UpdateTime:          0,
					UpdateAt:            0,
					DeleteAt:            0,
					DeleteReason:        "",
					CreateTxHash:        common.HexToHash("1"),
					UpdateTxHash:        common.HexToHash("1"),
					SealTxHash:          common.HexToHash("1"),
				},
			}}, nil
		},
	).Times(1)
	objects, err := a.GfSpListObjectsByBucketName(context.Background(), &types.GfSpListObjectsByBucketNameRequest{
		BucketName:        "barry",
		AccountId:         "0xe978A9160BC061f602fa083e9C68539C549A421D",
		MaxKeys:           11110,
		StartAfter:        "test",
		ContinuationToken: "",
		Delimiter:         "/",
		Prefix:            "/folder1",
		IncludeRemoved:    false,
	})
	assert.Nil(t, err)
	assert.Equal(t, "barry", objects.Objects[0].ObjectInfo.BucketName)
}

func TestMetadataModular_GfSpListObjectsByBucketName_Success3(t *testing.T) {
	a := setup(t)
	ctrl := gomock.NewController(t)
	m := bsdb.NewMockBSDB(ctrl)
	a.baseApp.SetGfBsDB(m)
	// the listing resolves the bucket owner to decide whether private objects
	// belong in the response
	m.EXPECT().GetBucketByName(gomock.Any(), gomock.Any()).Return(nil, nil).AnyTimes()
	m.EXPECT().ListObjectsByBucketName(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(string, string, string, string, int, bool, bool) ([]*bsdb.ListObjectsResult, error) {
			return []*bsdb.ListObjectsResult{
				&bsdb.ListObjectsResult{
					PathName:   "/folder1",
					ResultType: "object",
					Object: &bsdb.Object{
						ID:                  1,
						Creator:             common.HexToAddress("0xe978A9160BC061f602fa083e9C68539C549A421D"),
						Operator:            common.HexToAddress("0xe978A9160BC061f602fa083e9C68539C549A421D"),
						Owner:               common.HexToAddress("0xe978A9160BC061f602fa083e9C68539C549A421D"),
						LocalVirtualGroupId: 0,
						BucketName:          "barry",
						ObjectName:          "1111",
						ObjectID:            common.HexToHash("1"),
						BucketID:            common.HexToHash("1"),
						PayloadSize:         0,
						Visibility:          "",
						ContentType:         "",
						CreateAt:            0,
						CreateTime:          0,
						ObjectStatus:        "",
						RedundancyType:      "",
						SourceType:          "",
						Checksums:           nil,
						LockedBalance:       common.HexToHash("1"),
						Removed:             false,
						UpdateTime:          0,
						UpdateAt:            0,
						DeleteAt:            0,
						DeleteReason:        "",
						CreateTxHash:        common.HexToHash("1"),
						UpdateTxHash:        common.HexToHash("1"),
						SealTxHash:          common.HexToHash("1"),
					},
				},
				&bsdb.ListObjectsResult{
					PathName:   "/folder1",
					ResultType: "common_prefix",
					Object: &bsdb.Object{
						ID:                  1,
						Creator:             common.HexToAddress("0xe978A9160BC061f602fa083e9C68539C549A421D"),
						Operator:            common.HexToAddress("0xe978A9160BC061f602fa083e9C68539C549A421D"),
						Owner:               common.HexToAddress("0xe978A9160BC061f602fa083e9C68539C549A421D"),
						LocalVirtualGroupId: 0,
						BucketName:          "barry",
						ObjectName:          "2222",
						ObjectID:            common.HexToHash("2"),
						BucketID:            common.HexToHash("2"),
						PayloadSize:         0,
						Visibility:          "",
						ContentType:         "",
						CreateAt:            0,
						CreateTime:          0,
						ObjectStatus:        "",
						RedundancyType:      "",
						SourceType:          "",
						Checksums:           nil,
						LockedBalance:       common.HexToHash("2"),
						Removed:             false,
						UpdateTime:          0,
						UpdateAt:            0,
						DeleteAt:            0,
						DeleteReason:        "",
						CreateTxHash:        common.HexToHash("2"),
						UpdateTxHash:        common.HexToHash("2"),
						SealTxHash:          common.HexToHash("2"),
					},
				},
				&bsdb.ListObjectsResult{
					PathName:   "/folder1",
					ResultType: "common_prefix",
					Object: &bsdb.Object{
						ID:                  1,
						Creator:             common.HexToAddress("0xe978A9160BC061f602fa083e9C68539C549A421D"),
						Operator:            common.HexToAddress("0xe978A9160BC061f602fa083e9C68539C549A421D"),
						Owner:               common.HexToAddress("0xe978A9160BC061f602fa083e9C68539C549A421D"),
						LocalVirtualGroupId: 0,
						BucketName:          "barry",
						ObjectName:          "3333",
						ObjectID:            common.HexToHash("3"),
						BucketID:            common.HexToHash("3"),
						PayloadSize:         0,
						Visibility:          "",
						ContentType:         "",
						CreateAt:            0,
						CreateTime:          0,
						ObjectStatus:        "",
						RedundancyType:      "",
						SourceType:          "",
						Checksums:           nil,
						LockedBalance:       common.HexToHash("3"),
						Removed:             false,
						UpdateTime:          0,
						UpdateAt:            0,
						DeleteAt:            0,
						DeleteReason:        "",
						CreateTxHash:        common.HexToHash("3"),
						UpdateTxHash:        common.HexToHash("3"),
						SealTxHash:          common.HexToHash("3"),
					},
				},
			}, nil
		},
	).Times(1)
	objects, err := a.GfSpListObjectsByBucketName(context.Background(), &types.GfSpListObjectsByBucketNameRequest{
		BucketName:        "barry",
		AccountId:         "0xe978A9160BC061f602fa083e9C68539C549A421D",
		MaxKeys:           1,
		StartAfter:        "test",
		ContinuationToken: "",
		Delimiter:         "",
		Prefix:            "/folder1",
		IncludeRemoved:    false,
	})
	assert.Nil(t, err)
	assert.Equal(t, "barry", objects.Objects[0].ObjectInfo.BucketName)
}

func TestMetadataModular_GfSpListObjectsByBucketName_Success4(t *testing.T) {
	a := setup(t)
	ctrl := gomock.NewController(t)
	m := bsdb.NewMockBSDB(ctrl)
	a.baseApp.SetGfBsDB(m)
	// the listing resolves the bucket owner to decide whether private objects
	// belong in the response
	m.EXPECT().GetBucketByName(gomock.Any(), gomock.Any()).Return(nil, nil).AnyTimes()
	m.EXPECT().ListObjectsByBucketName(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(string, string, string, string, int, bool, bool) ([]*bsdb.ListObjectsResult, error) {
			return []*bsdb.ListObjectsResult{
				&bsdb.ListObjectsResult{
					PathName:   "/folder1",
					ResultType: "object",
					Object: &bsdb.Object{
						ID:                  1,
						Creator:             common.HexToAddress("0xe978A9160BC061f602fa083e9C68539C549A421D"),
						Operator:            common.HexToAddress("0xe978A9160BC061f602fa083e9C68539C549A421D"),
						Owner:               common.HexToAddress("0xe978A9160BC061f602fa083e9C68539C549A421D"),
						LocalVirtualGroupId: 0,
						BucketName:          "barry",
						ObjectName:          "1111",
						ObjectID:            common.HexToHash("1"),
						BucketID:            common.HexToHash("1"),
						PayloadSize:         0,
						Visibility:          "",
						ContentType:         "",
						CreateAt:            0,
						CreateTime:          0,
						ObjectStatus:        "",
						RedundancyType:      "",
						SourceType:          "",
						Checksums:           nil,
						LockedBalance:       common.HexToHash("1"),
						Removed:             false,
						UpdateTime:          0,
						UpdateAt:            0,
						DeleteAt:            0,
						DeleteReason:        "",
						CreateTxHash:        common.HexToHash("1"),
						UpdateTxHash:        common.HexToHash("1"),
						SealTxHash:          common.HexToHash("1"),
					},
				},
				&bsdb.ListObjectsResult{
					PathName:   "/folder1",
					ResultType: "common_prefix",
					Object: &bsdb.Object{
						ID:                  1,
						Creator:             common.HexToAddress("0xe978A9160BC061f602fa083e9C68539C549A421D"),
						Operator:            common.HexToAddress("0xe978A9160BC061f602fa083e9C68539C549A421D"),
						Owner:               common.HexToAddress("0xe978A9160BC061f602fa083e9C68539C549A421D"),
						LocalVirtualGroupId: 0,
						BucketName:          "barry",
						ObjectName:          "2222",
						ObjectID:            common.HexToHash("2"),
						BucketID:            common.HexToHash("2"),
						PayloadSize:         0,
						Visibility:          "",
						ContentType:         "",
						CreateAt:            0,
						CreateTime:          0,
						ObjectStatus:        "",
						RedundancyType:      "",
						SourceType:          "",
						Checksums:           nil,
						LockedBalance:       common.HexToHash("2"),
						Removed:             false,
						UpdateTime:          0,
						UpdateAt:            0,
						DeleteAt:            0,
						DeleteReason:        "",
						CreateTxHash:        common.HexToHash("2"),
						UpdateTxHash:        common.HexToHash("2"),
						SealTxHash:          common.HexToHash("2"),
					},
				},
			}, nil
		},
	).Times(1)
	objects, err := a.GfSpListObjectsByBucketName(context.Background(), &types.GfSpListObjectsByBucketNameRequest{
		BucketName:        "barry",
		AccountId:         "0xe978A9160BC061f602fa083e9C68539C549A421D",
		MaxKeys:           1,
		StartAfter:        "test",
		ContinuationToken: "",
		Delimiter:         "",
		Prefix:            "/folder1",
		IncludeRemoved:    false,
	})
	assert.Nil(t, err)
	assert.Equal(t, "barry", objects.Objects[0].ObjectInfo.BucketName)
}

func TestMetadataModular_GfSpListObjectsByBucketName_Failed(t *testing.T) {
	a := setup(t)
	ctrl := gomock.NewController(t)
	m := bsdb.NewMockBSDB(ctrl)
	a.baseApp.SetGfBsDB(m)
	// the listing resolves the bucket owner to decide whether private objects
	// belong in the response
	m.EXPECT().GetBucketByName(gomock.Any(), gomock.Any()).Return(nil, nil).AnyTimes()
	m.EXPECT().ListObjectsByBucketName(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(string, string, string, string, int, bool, bool) ([]*bsdb.ListObjectsResult, error) {
			return nil, ErrExceedRequest
		},
	).Times(1)
	_, err := a.GfSpListObjectsByBucketName(context.Background(), &types.GfSpListObjectsByBucketNameRequest{
		BucketName:        "barry",
		AccountId:         "0xe978A9160BC061f602fa083e9C68539C549A421D",
		MaxKeys:           11110,
		StartAfter:        "test",
		ContinuationToken: "",
		Delimiter:         "/",
		Prefix:            "/folder1",
		IncludeRemoved:    false,
	})
	assert.NotNil(t, err)
}

func TestMetadataModular_GfSpListDeletedObjectsByBlockNumberRange_Success(t *testing.T) {
	a := setup(t)
	ctrl := gomock.NewController(t)
	m := bsdb.NewMockBSDB(ctrl)
	a.baseApp.SetGfBsDB(m)
	m.EXPECT().GetLatestBlockNumber().DoAndReturn(
		func() (uint64, error) {
			return 10, nil
		},
	).Times(1)
	m.EXPECT().ListDeletedObjectsByBlockNumberRange(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(uint64, uint64, bool) ([]*bsdb.Object, error) {
			return []*bsdb.Object{
				&bsdb.Object{
					ID:                  1,
					Creator:             common.HexToAddress("0xe978A9160BC061f602fa083e9C68539C549A421D"),
					Operator:            common.HexToAddress("0xe978A9160BC061f602fa083e9C68539C549A421D"),
					Owner:               common.HexToAddress("0xe978A9160BC061f602fa083e9C68539C549A421D"),
					LocalVirtualGroupId: 0,
					BucketName:          "barry",
					ObjectName:          "2222",
					ObjectID:            common.HexToHash("2"),
					BucketID:            common.HexToHash("2"),
					PayloadSize:         0,
					Visibility:          "",
					ContentType:         "",
					CreateAt:            0,
					CreateTime:          0,
					ObjectStatus:        "",
					RedundancyType:      "",
					SourceType:          "",
					Checksums:           nil,
					LockedBalance:       common.HexToHash("2"),
					Removed:             false,
					UpdateTime:          0,
					UpdateAt:            0,
					DeleteAt:            0,
					DeleteReason:        "",
					CreateTxHash:        common.HexToHash("2"),
					UpdateTxHash:        common.HexToHash("2"),
					SealTxHash:          common.HexToHash("2"),
				},
			}, nil
		},
	).Times(1)
	objects, err := a.GfSpListDeletedObjectsByBlockNumberRange(context.Background(), &types.GfSpListDeletedObjectsByBlockNumberRangeRequest{
		StartBlockNumber: uint64(0),
		EndBlockNumber:   uint64(8),
		IncludePrivate:   false,
	})
	assert.Nil(t, err)
	assert.Equal(t, "barry", objects.Objects[0].ObjectInfo.BucketName)
}

func TestMetadataModular_GfSpListDeletedObjectsByBlockNumberRange_Failed(t *testing.T) {
	a := setup(t)
	ctrl := gomock.NewController(t)
	m := bsdb.NewMockBSDB(ctrl)
	a.baseApp.SetGfBsDB(m)
	m.EXPECT().GetLatestBlockNumber().DoAndReturn(
		func() (int64, error) {
			return 0, ErrExceedRequest
		},
	).Times(1)
	_, err := a.GfSpListDeletedObjectsByBlockNumberRange(context.Background(), &types.GfSpListDeletedObjectsByBlockNumberRangeRequest{
		StartBlockNumber: uint64(0),
		EndBlockNumber:   uint64(8),
		IncludePrivate:   false,
	})
	assert.NotNil(t, err)
}

func TestMetadataModular_GfSpListDeletedObjectsByBlockNumberRange_Failed2(t *testing.T) {
	a := setup(t)
	ctrl := gomock.NewController(t)
	m := bsdb.NewMockBSDB(ctrl)
	a.baseApp.SetGfBsDB(m)
	m.EXPECT().GetLatestBlockNumber().DoAndReturn(
		func() (uint64, error) {
			return 10, nil
		},
	).Times(1)
	m.EXPECT().ListDeletedObjectsByBlockNumberRange(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(uint64, uint64, bool) ([]*bsdb.Object, error) {
			return nil, ErrExceedRequest
		},
	).Times(1)
	_, err := a.GfSpListDeletedObjectsByBlockNumberRange(context.Background(), &types.GfSpListDeletedObjectsByBlockNumberRangeRequest{
		StartBlockNumber: uint64(0),
		EndBlockNumber:   uint64(8),
		IncludePrivate:   false,
	})
	assert.NotNil(t, err)
}

// deletedObjectsAt returns one deleted object for each block number.
func deletedObjectsAt(blockNumbers ...int64) []*bsdb.Object {
	objects := make([]*bsdb.Object, 0, len(blockNumbers))
	for i, blockNumber := range blockNumbers {
		objects = append(objects, &bsdb.Object{ObjectID: common.BigToHash(big.NewInt(int64(i))), Removed: true, UpdateAt: blockNumber})
	}
	return objects
}

// A full list may end in the middle of a block. The reply leaves that block to the next request.
func TestMetadataModular_GfSpListDeletedObjectsByBlockNumberRange_FullListEndsAtWholeBlock(t *testing.T) {
	a := setup(t)
	m := bsdb.NewMockBSDB(gomock.NewController(t))
	a.baseApp.SetGfBsDB(m)
	blockNumbers := make([]int64, bsdb.DeletedObjectsDefaultSize)
	for i := range blockNumbers {
		blockNumbers[i] = 5
		if i >= 600 {
			blockNumbers[i] = 7
		}
	}
	m.EXPECT().GetLatestBlockNumber().Return(uint64(10), nil)
	m.EXPECT().ListDeletedObjectsByBlockNumberRange(uint64(1), uint64(8), true).Return(deletedObjectsAt(blockNumbers...), nil)

	resp, err := a.GfSpListDeletedObjectsByBlockNumberRange(context.Background(), &types.GfSpListDeletedObjectsByBlockNumberRangeRequest{
		StartBlockNumber: 1, EndBlockNumber: 8, IncludePrivate: true,
	})
	assert.NoError(t, err)
	assert.Equal(t, 600, len(resp.Objects))
	assert.Equal(t, uint64(6), resp.EndBlockNumber)
}

// A block with more deleted objects than a list holds is returned whole.
func TestMetadataModular_GfSpListDeletedObjectsByBlockNumberRange_FullListOfOneBlock(t *testing.T) {
	a := setup(t)
	m := bsdb.NewMockBSDB(gomock.NewController(t))
	a.baseApp.SetGfBsDB(m)
	block := func(count int) []*bsdb.Object {
		blockNumbers := make([]int64, count)
		for i := range blockNumbers {
			blockNumbers[i] = 5
		}
		return deletedObjectsAt(blockNumbers...)
	}
	m.EXPECT().GetLatestBlockNumber().Return(uint64(10), nil)
	m.EXPECT().ListDeletedObjectsByBlockNumberRange(uint64(1), uint64(8), true).Return(block(bsdb.DeletedObjectsDefaultSize), nil)
	m.EXPECT().ListDeletedObjectsByBlockNumberRange(uint64(5), uint64(5), true).Return(block(2500), nil)

	resp, err := a.GfSpListDeletedObjectsByBlockNumberRange(context.Background(), &types.GfSpListDeletedObjectsByBlockNumberRangeRequest{
		StartBlockNumber: 1, EndBlockNumber: 8, IncludePrivate: true,
	})
	assert.NoError(t, err)
	assert.Equal(t, 2500, len(resp.Objects))
	assert.Equal(t, uint64(5), resp.EndBlockNumber)
}

// A list that is not full covers the whole range.
func TestMetadataModular_GfSpListDeletedObjectsByBlockNumberRange_ShortListCoversTheRange(t *testing.T) {
	a := setup(t)
	m := bsdb.NewMockBSDB(gomock.NewController(t))
	a.baseApp.SetGfBsDB(m)
	m.EXPECT().GetLatestBlockNumber().Return(uint64(10), nil)
	m.EXPECT().ListDeletedObjectsByBlockNumberRange(uint64(1), uint64(8), true).Return(deletedObjectsAt(5, 5, 7), nil)

	resp, err := a.GfSpListDeletedObjectsByBlockNumberRange(context.Background(), &types.GfSpListDeletedObjectsByBlockNumberRangeRequest{
		StartBlockNumber: 1, EndBlockNumber: 8, IncludePrivate: true,
	})
	assert.NoError(t, err)
	assert.Equal(t, 3, len(resp.Objects))
	assert.Equal(t, uint64(8), resp.EndBlockNumber)
}

func TestMetadataModular_GfSpGetObjectMeta_Success(t *testing.T) {
	a := setup(t)
	ctrl := gomock.NewController(t)
	m := bsdb.NewMockBSDB(ctrl)
	a.baseApp.SetGfBsDB(m)
	m.EXPECT().GetObjectByName(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(string, string, bool) (*bsdb.Object, error) {
			return &bsdb.Object{
				ID:                  1,
				Creator:             common.HexToAddress("0xe978A9160BC061f602fa083e9C68539C549A421D"),
				Operator:            common.HexToAddress("0xe978A9160BC061f602fa083e9C68539C549A421D"),
				Owner:               common.HexToAddress("0xe978A9160BC061f602fa083e9C68539C549A421D"),
				LocalVirtualGroupId: 0,
				BucketName:          "barry",
				ObjectName:          "2222",
				ObjectID:            common.HexToHash("2"),
				BucketID:            common.HexToHash("2"),
				PayloadSize:         0,
				Visibility:          "",
				ContentType:         "",
				CreateAt:            0,
				CreateTime:          0,
				ObjectStatus:        "",
				RedundancyType:      "",
				SourceType:          "",
				Checksums:           nil,
				LockedBalance:       common.HexToHash("2"),
				Removed:             false,
				UpdateTime:          0,
				UpdateAt:            0,
				DeleteAt:            0,
				DeleteReason:        "",
				CreateTxHash:        common.HexToHash("2"),
				UpdateTxHash:        common.HexToHash("2"),
				SealTxHash:          common.HexToHash("2"),
			}, nil
		},
	).Times(1)
	object, err := a.GfSpGetObjectMeta(context.Background(), &types.GfSpGetObjectMetaRequest{
		ObjectName:     "2222",
		BucketName:     "barry",
		IncludePrivate: false,
	})
	assert.Nil(t, err)
	assert.Equal(t, "2222", object.Object.ObjectInfo.ObjectName)
}

func TestMetadataModular_GfSpGetObjectMeta_Failed(t *testing.T) {
	a := setup(t)
	ctrl := gomock.NewController(t)
	m := bsdb.NewMockBSDB(ctrl)
	a.baseApp.SetGfBsDB(m)
	m.EXPECT().GetObjectByName(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(string, string, bool) (*bsdb.Object, error) {
			return nil, ErrExceedRequest
		},
	).Times(1)
	_, err := a.GfSpGetObjectMeta(context.Background(), &types.GfSpGetObjectMetaRequest{
		ObjectName:     "2",
		BucketName:     "barry",
		IncludePrivate: false,
	})
	assert.NotNil(t, err)
}

func TestMetadataModular_GfSpGetObjectMeta_Failed2(t *testing.T) {
	a := setup(t)
	ctrl := gomock.NewController(t)
	m := bsdb.NewMockBSDB(ctrl)
	a.baseApp.SetGfBsDB(m)
	_, err := a.GfSpGetObjectMeta(context.Background(), &types.GfSpGetObjectMetaRequest{
		ObjectName:     "",
		BucketName:     "barry",
		IncludePrivate: false,
	})
	assert.NotNil(t, err)
}

func TestMetadataModular_GfSpGetObjectMeta_Failed3(t *testing.T) {
	a := setup(t)
	ctrl := gomock.NewController(t)
	m := bsdb.NewMockBSDB(ctrl)
	a.baseApp.SetGfBsDB(m)
	m.EXPECT().GetObjectByName(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(string, string, bool) (*bsdb.Object, error) {
			return nil, gorm.ErrRecordNotFound
		},
	).Times(1)
	_, err := a.GfSpGetObjectMeta(context.Background(), &types.GfSpGetObjectMetaRequest{
		ObjectName:     "test",
		BucketName:     "test",
		IncludePrivate: false,
	})
	assert.NotNil(t, err)
	assert.Equal(t, ErrNoSuchObject, err)
}

func TestMetadataModular_GfSpListObjectsByIDs_Success(t *testing.T) {
	a := setup(t)
	ctrl := gomock.NewController(t)
	m := bsdb.NewMockBSDB(ctrl)
	a.baseApp.SetGfBsDB(m)
	m.EXPECT().ListObjectsByIDs(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func([]common.Hash, bool, bool) ([]*bsdb.Object, error) {
			return []*bsdb.Object{
				&bsdb.Object{
					ID:                  1,
					Creator:             common.HexToAddress("0xe978A9160BC061f602fa083e9C68539C549A421D"),
					Operator:            common.HexToAddress("0xe978A9160BC061f602fa083e9C68539C549A421D"),
					Owner:               common.HexToAddress("0xe978A9160BC061f602fa083e9C68539C549A421D"),
					LocalVirtualGroupId: 0,
					BucketName:          "barry",
					ObjectName:          "2222",
					ObjectID:            common.HexToHash("2"),
					BucketID:            common.HexToHash("2"),
					PayloadSize:         0,
					Visibility:          "",
					ContentType:         "",
					CreateAt:            0,
					CreateTime:          0,
					ObjectStatus:        "",
					RedundancyType:      "",
					SourceType:          "",
					Checksums:           nil,
					LockedBalance:       common.HexToHash("2"),
					Removed:             false,
					UpdateTime:          0,
					UpdateAt:            0,
					DeleteAt:            0,
					DeleteReason:        "",
					CreateTxHash:        common.HexToHash("2"),
					UpdateTxHash:        common.HexToHash("2"),
					SealTxHash:          common.HexToHash("2"),
				},
			}, nil
		},
	).Times(1)
	objects, err := a.GfSpListObjectsByIDs(context.Background(), &types.GfSpListObjectsByIDsRequest{
		ObjectIds:      []uint64{1},
		IncludeRemoved: true,
	})
	assert.Nil(t, err)
	assert.Equal(t, "2222", objects.Objects[2].ObjectInfo.ObjectName)
}

func TestMetadataModular_GfSpListObjectsByIDs_Failed(t *testing.T) {
	a := setup(t)
	ctrl := gomock.NewController(t)
	m := bsdb.NewMockBSDB(ctrl)
	a.baseApp.SetGfBsDB(m)
	m.EXPECT().ListObjectsByIDs(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func([]common.Hash, bool, bool) ([]*bsdb.Object, error) {
			return nil, ErrExceedRequest
		},
	).Times(1)
	_, err := a.GfSpListObjectsByIDs(context.Background(), &types.GfSpListObjectsByIDsRequest{
		ObjectIds:      []uint64{1},
		IncludeRemoved: true,
	})
	assert.NotNil(t, err)
}

func TestMetadataModular_GfSpListObjectsByIDs_ExcludesPrivate(t *testing.T) {
	a := setup(t)
	ctrl := gomock.NewController(t)
	m := bsdb.NewMockBSDB(ctrl)
	a.baseApp.SetGfBsDB(m)
	var capturedIncludePrivate bool
	m.EXPECT().ListObjectsByIDs(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(ids []common.Hash, includeRemoved bool, includePrivate bool) ([]*bsdb.Object, error) {
			capturedIncludePrivate = includePrivate
			return nil, nil
		},
	).Times(1)
	_, err := a.GfSpListObjectsByIDs(context.Background(), &types.GfSpListObjectsByIDsRequest{
		ObjectIds: []uint64{1},
	})
	assert.Nil(t, err)
	assert.False(t, capturedIncludePrivate)
}

func TestMetadataModular_GfSpListObjectsByIDsInternal_IncludesPrivate(t *testing.T) {
	a := setup(t)
	ctrl := gomock.NewController(t)
	m := bsdb.NewMockBSDB(ctrl)
	a.baseApp.SetGfBsDB(m)
	var capturedIncludePrivate bool
	m.EXPECT().ListObjectsByIDs(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(ids []common.Hash, includeRemoved bool, includePrivate bool) ([]*bsdb.Object, error) {
			capturedIncludePrivate = includePrivate
			return nil, nil
		},
	).Times(1)
	_, err := a.GfSpListObjectsByIDsInternal(context.Background(), &types.GfSpListObjectsByIDsInternalRequest{
		ObjectIds: []uint64{1},
	})
	assert.Nil(t, err)
	assert.True(t, capturedIncludePrivate)
}

func TestMetadataModular_GfSpListObjectsInGVGAndBucket_Success(t *testing.T) {
	a := setup(t)
	ctrl := gomock.NewController(t)
	m := bsdb.NewMockBSDB(ctrl)
	a.baseApp.SetGfBsDB(m)
	m.EXPECT().ListObjectsInGVGAndBucket(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(common.Hash, uint32, common.Hash, int) ([]*bsdb.Object, *bsdb.Bucket, error) {
			return []*bsdb.Object{
					&bsdb.Object{
						ID:                  1,
						Creator:             common.HexToAddress("0xe978A9160BC061f602fa083e9C68539C549A421D"),
						Operator:            common.HexToAddress("0xe978A9160BC061f602fa083e9C68539C549A421D"),
						Owner:               common.HexToAddress("0xe978A9160BC061f602fa083e9C68539C549A421D"),
						LocalVirtualGroupId: 0,
						BucketName:          "barry",
						ObjectName:          "2222",
						ObjectID:            common.HexToHash("2"),
						BucketID:            common.HexToHash("2"),
						PayloadSize:         0,
						Visibility:          "",
						ContentType:         "",
						CreateAt:            0,
						CreateTime:          0,
						ObjectStatus:        "",
						RedundancyType:      "",
						SourceType:          "",
						Checksums:           nil,
						LockedBalance:       common.HexToHash("2"),
						Removed:             false,
						UpdateTime:          0,
						UpdateAt:            0,
						DeleteAt:            0,
						DeleteReason:        "",
						CreateTxHash:        common.HexToHash("2"),
						UpdateTxHash:        common.HexToHash("2"),
						SealTxHash:          common.HexToHash("2"),
					},
				},
				&bsdb.Bucket{
					ID:                         848,
					Owner:                      common.HexToAddress("0x11E0A11A7A01E2E757447B52FBD7152004AC699D"),
					Operator:                   common.HexToAddress("0x11E0A11A7A01E2E757447B52FBD7152004AC699D"),
					BucketName:                 "barry",
					Visibility:                 "VISIBILITY_TYPE_PRIVATE",
					BucketID:                   common.HexToHash("0x0000000000000000000000000000000000000000000000000000000000000001"),
					SourceType:                 "SOURCE_TYPE_ORIGIN",
					CreateAt:                   0,
					CreateTime:                 0,
					CreateTxHash:               common.HexToHash("0x0F508E101FF83B79DF357212029B05D1FCC585B50D479FB7E68D6E1A68E8BDD4"),
					PaymentAddress:             common.HexToAddress("0x11E0A11A7A01E2E757447B52FBD7152004AC699D"),
					GlobalVirtualGroupFamilyID: 1,
					ChargedReadQuota:           0,
					PaymentPriceTime:           0,
					Removed:                    false,
					Status:                     "",
					DeleteAt:                   0,
					DeleteReason:               "",
					UpdateAt:                   0,
					UpdateTxHash:               common.HexToHash("0x0F508E101FF83B79DF357212029B05D1FCC585B50D479FB7E68D6E1A68E8BDD4"),
					UpdateTime:                 0,
				}, nil
		},
	).Times(1)
	m.EXPECT().GetGvgByBucketAndLvgID(gomock.Any(), gomock.Any()).DoAndReturn(
		func(common.Hash, uint32) (*bsdb.GlobalVirtualGroup, error) {
			return &bsdb.GlobalVirtualGroup{
				ID:                    1,
				GlobalVirtualGroupId:  1,
				FamilyId:              1,
				PrimarySpId:           1,
				SecondarySpIds:        []uint32{1},
				StoredSize:            0,
				VirtualPaymentAddress: common.HexToAddress("0xe978A9160BC061f602fa083e9C68539C549A421D"),
				TotalDeposit:          nil,
				CreateAt:              0,
				CreateTxHash:          common.HexToHash("1"),
				CreateTime:            0,
				UpdateAt:              0,
				UpdateTxHash:          common.HexToHash("1"),
				UpdateTime:            0,
				Removed:               false,
			}, nil
		},
	).Times(1)
	objects, err := a.GfSpListObjectsInGVGAndBucket(context.Background(), &types.GfSpListObjectsInGVGAndBucketRequest{
		GvgId:      1,
		BucketId:   1,
		StartAfter: 0,
		Limit:      0,
	})
	assert.Nil(t, err)
	assert.Equal(t, "2222", objects.Objects[0].Object.ObjectInfo.ObjectName)
}

func TestMetadataModular_GfSpListObjectsInGVGAndBucket_Success2(t *testing.T) {
	a := setup(t)
	ctrl := gomock.NewController(t)
	m := bsdb.NewMockBSDB(ctrl)
	a.baseApp.SetGfBsDB(m)
	m.EXPECT().ListObjectsInGVGAndBucket(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(common.Hash, uint32, common.Hash, int) ([]*bsdb.Object, *bsdb.Bucket, error) {
			return []*bsdb.Object{
					&bsdb.Object{
						ID:                  1,
						Creator:             common.HexToAddress("0xe978A9160BC061f602fa083e9C68539C549A421D"),
						Operator:            common.HexToAddress("0xe978A9160BC061f602fa083e9C68539C549A421D"),
						Owner:               common.HexToAddress("0xe978A9160BC061f602fa083e9C68539C549A421D"),
						LocalVirtualGroupId: 0,
						BucketName:          "barry",
						ObjectName:          "2222",
						ObjectID:            common.HexToHash("2"),
						BucketID:            common.HexToHash("2"),
						PayloadSize:         0,
						Visibility:          "",
						ContentType:         "",
						CreateAt:            0,
						CreateTime:          0,
						ObjectStatus:        "",
						RedundancyType:      "",
						SourceType:          "",
						Checksums:           nil,
						LockedBalance:       common.HexToHash("2"),
						Removed:             false,
						UpdateTime:          0,
						UpdateAt:            0,
						DeleteAt:            0,
						DeleteReason:        "",
						CreateTxHash:        common.HexToHash("2"),
						UpdateTxHash:        common.HexToHash("2"),
						SealTxHash:          common.HexToHash("2"),
					},
				},
				&bsdb.Bucket{
					ID:                         848,
					Owner:                      common.HexToAddress("0x11E0A11A7A01E2E757447B52FBD7152004AC699D"),
					Operator:                   common.HexToAddress("0x11E0A11A7A01E2E757447B52FBD7152004AC699D"),
					BucketName:                 "barry",
					Visibility:                 "VISIBILITY_TYPE_PRIVATE",
					BucketID:                   common.HexToHash("0x0000000000000000000000000000000000000000000000000000000000000001"),
					SourceType:                 "SOURCE_TYPE_ORIGIN",
					CreateAt:                   0,
					CreateTime:                 0,
					CreateTxHash:               common.HexToHash("0x0F508E101FF83B79DF357212029B05D1FCC585B50D479FB7E68D6E1A68E8BDD4"),
					PaymentAddress:             common.HexToAddress("0x11E0A11A7A01E2E757447B52FBD7152004AC699D"),
					GlobalVirtualGroupFamilyID: 1,
					ChargedReadQuota:           0,
					PaymentPriceTime:           0,
					Removed:                    false,
					Status:                     "",
					DeleteAt:                   0,
					DeleteReason:               "",
					UpdateAt:                   0,
					UpdateTxHash:               common.HexToHash("0x0F508E101FF83B79DF357212029B05D1FCC585B50D479FB7E68D6E1A68E8BDD4"),
					UpdateTime:                 0,
				}, nil
		},
	).Times(1)
	m.EXPECT().GetGvgByBucketAndLvgID(gomock.Any(), gomock.Any()).DoAndReturn(
		func(common.Hash, uint32) (*bsdb.GlobalVirtualGroup, error) {
			return &bsdb.GlobalVirtualGroup{
				ID:                    1,
				GlobalVirtualGroupId:  1,
				FamilyId:              1,
				PrimarySpId:           1,
				SecondarySpIds:        []uint32{1},
				StoredSize:            0,
				VirtualPaymentAddress: common.HexToAddress("0xe978A9160BC061f602fa083e9C68539C549A421D"),
				TotalDeposit:          nil,
				CreateAt:              0,
				CreateTxHash:          common.HexToHash("1"),
				CreateTime:            0,
				UpdateAt:              0,
				UpdateTxHash:          common.HexToHash("1"),
				UpdateTime:            0,
				Removed:               false,
			}, nil
		},
	).Times(1)
	objects, err := a.GfSpListObjectsInGVGAndBucket(context.Background(), &types.GfSpListObjectsInGVGAndBucketRequest{
		GvgId:      1,
		BucketId:   1,
		StartAfter: 0,
		Limit:      11111,
	})
	assert.Nil(t, err)
	assert.Equal(t, "2222", objects.Objects[0].Object.ObjectInfo.ObjectName)
}

func TestMetadataModular_GfSpListObjectsInGVGAndBucket_Failed(t *testing.T) {
	a := setup(t)
	ctrl := gomock.NewController(t)
	m := bsdb.NewMockBSDB(ctrl)
	a.baseApp.SetGfBsDB(m)
	m.EXPECT().ListObjectsInGVGAndBucket(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(common.Hash, uint32, common.Hash, int) ([]*bsdb.Object, *bsdb.Bucket, error) {
			return []*bsdb.Object{
					&bsdb.Object{
						ID:                  1,
						Creator:             common.HexToAddress("0xe978A9160BC061f602fa083e9C68539C549A421D"),
						Operator:            common.HexToAddress("0xe978A9160BC061f602fa083e9C68539C549A421D"),
						Owner:               common.HexToAddress("0xe978A9160BC061f602fa083e9C68539C549A421D"),
						LocalVirtualGroupId: 0,
						BucketName:          "barry",
						ObjectName:          "2222",
						ObjectID:            common.HexToHash("2"),
						BucketID:            common.HexToHash("2"),
						PayloadSize:         0,
						Visibility:          "",
						ContentType:         "",
						CreateAt:            0,
						CreateTime:          0,
						ObjectStatus:        "",
						RedundancyType:      "",
						SourceType:          "",
						Checksums:           nil,
						LockedBalance:       common.HexToHash("2"),
						Removed:             false,
						UpdateTime:          0,
						UpdateAt:            0,
						DeleteAt:            0,
						DeleteReason:        "",
						CreateTxHash:        common.HexToHash("2"),
						UpdateTxHash:        common.HexToHash("2"),
						SealTxHash:          common.HexToHash("2"),
					},
				},
				&bsdb.Bucket{
					ID:                         848,
					Owner:                      common.HexToAddress("0x11E0A11A7A01E2E757447B52FBD7152004AC699D"),
					Operator:                   common.HexToAddress("0x11E0A11A7A01E2E757447B52FBD7152004AC699D"),
					BucketName:                 "barry",
					Visibility:                 "VISIBILITY_TYPE_PRIVATE",
					BucketID:                   common.HexToHash("0x0000000000000000000000000000000000000000000000000000000000000001"),
					SourceType:                 "SOURCE_TYPE_ORIGIN",
					CreateAt:                   0,
					CreateTime:                 0,
					CreateTxHash:               common.HexToHash("0x0F508E101FF83B79DF357212029B05D1FCC585B50D479FB7E68D6E1A68E8BDD4"),
					PaymentAddress:             common.HexToAddress("0x11E0A11A7A01E2E757447B52FBD7152004AC699D"),
					GlobalVirtualGroupFamilyID: 1,
					ChargedReadQuota:           0,
					PaymentPriceTime:           0,
					Removed:                    false,
					Status:                     "",
					DeleteAt:                   0,
					DeleteReason:               "",
					UpdateAt:                   0,
					UpdateTxHash:               common.HexToHash("0x0F508E101FF83B79DF357212029B05D1FCC585B50D479FB7E68D6E1A68E8BDD4"),
					UpdateTime:                 0,
				}, nil
		},
	).Times(1)
	m.EXPECT().GetGvgByBucketAndLvgID(gomock.Any(), gomock.Any()).DoAndReturn(
		func(common.Hash, uint32) (*bsdb.GlobalVirtualGroup, error) {
			return nil, ErrExceedRequest
		},
	).Times(1)
	_, err := a.GfSpListObjectsInGVGAndBucket(context.Background(), &types.GfSpListObjectsInGVGAndBucketRequest{
		GvgId:      1,
		BucketId:   1,
		StartAfter: 0,
		Limit:      11111,
	})
	assert.NotNil(t, err)
}

func TestMetadataModular_GfSpListObjectsInGVGAndBucket_Failed2(t *testing.T) {
	a := setup(t)
	ctrl := gomock.NewController(t)
	m := bsdb.NewMockBSDB(ctrl)
	a.baseApp.SetGfBsDB(m)
	m.EXPECT().ListObjectsInGVGAndBucket(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(common.Hash, uint32, common.Hash, int) ([]*bsdb.Object, *bsdb.Bucket, error) {
			return nil, nil, ErrExceedRequest
		},
	).Times(1)
	_, err := a.GfSpListObjectsInGVGAndBucket(context.Background(), &types.GfSpListObjectsInGVGAndBucketRequest{
		GvgId:      1,
		BucketId:   1,
		StartAfter: 0,
		Limit:      11111,
	})
	assert.NotNil(t, err)
}

func TestMetadataModular_GfSpListObjectsByGVGAndBucketForGC_Success(t *testing.T) {
	a := setup(t)
	ctrl := gomock.NewController(t)
	m := bsdb.NewMockBSDB(ctrl)
	a.baseApp.SetGfBsDB(m)
	m.EXPECT().ListObjectsByGVGAndBucketForGC(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(common.Hash, uint32, common.Hash, int) ([]*bsdb.Object, *bsdb.Bucket, error) {
			return []*bsdb.Object{
					&bsdb.Object{
						ID:                  1,
						Creator:             common.HexToAddress("0xe978A9160BC061f602fa083e9C68539C549A421D"),
						Operator:            common.HexToAddress("0xe978A9160BC061f602fa083e9C68539C549A421D"),
						Owner:               common.HexToAddress("0xe978A9160BC061f602fa083e9C68539C549A421D"),
						LocalVirtualGroupId: 0,
						BucketName:          "barry",
						ObjectName:          "2222",
						ObjectID:            common.HexToHash("2"),
						BucketID:            common.HexToHash("2"),
						PayloadSize:         0,
						Visibility:          "",
						ContentType:         "",
						CreateAt:            0,
						CreateTime:          0,
						ObjectStatus:        "",
						RedundancyType:      "",
						SourceType:          "",
						Checksums:           nil,
						LockedBalance:       common.HexToHash("2"),
						Removed:             false,
						UpdateTime:          0,
						UpdateAt:            0,
						DeleteAt:            0,
						DeleteReason:        "",
						CreateTxHash:        common.HexToHash("2"),
						UpdateTxHash:        common.HexToHash("2"),
						SealTxHash:          common.HexToHash("2"),
					},
				},
				&bsdb.Bucket{
					ID:                         848,
					Owner:                      common.HexToAddress("0x11E0A11A7A01E2E757447B52FBD7152004AC699D"),
					Operator:                   common.HexToAddress("0x11E0A11A7A01E2E757447B52FBD7152004AC699D"),
					BucketName:                 "barry",
					Visibility:                 "VISIBILITY_TYPE_PRIVATE",
					BucketID:                   common.HexToHash("0x0000000000000000000000000000000000000000000000000000000000000001"),
					SourceType:                 "SOURCE_TYPE_ORIGIN",
					CreateAt:                   0,
					CreateTime:                 0,
					CreateTxHash:               common.HexToHash("0x0F508E101FF83B79DF357212029B05D1FCC585B50D479FB7E68D6E1A68E8BDD4"),
					PaymentAddress:             common.HexToAddress("0x11E0A11A7A01E2E757447B52FBD7152004AC699D"),
					GlobalVirtualGroupFamilyID: 1,
					ChargedReadQuota:           0,
					PaymentPriceTime:           0,
					Removed:                    false,
					Status:                     "",
					DeleteAt:                   0,
					DeleteReason:               "",
					UpdateAt:                   0,
					UpdateTxHash:               common.HexToHash("0x0F508E101FF83B79DF357212029B05D1FCC585B50D479FB7E68D6E1A68E8BDD4"),
					UpdateTime:                 0,
				}, nil
		},
	).Times(1)
	m.EXPECT().GetGvgByBucketAndLvgID(gomock.Any(), gomock.Any()).DoAndReturn(
		func(common.Hash, uint32) (*bsdb.GlobalVirtualGroup, error) {
			return &bsdb.GlobalVirtualGroup{
				ID:                    1,
				GlobalVirtualGroupId:  1,
				FamilyId:              1,
				PrimarySpId:           1,
				SecondarySpIds:        []uint32{1},
				StoredSize:            0,
				VirtualPaymentAddress: common.HexToAddress("0xe978A9160BC061f602fa083e9C68539C549A421D"),
				TotalDeposit:          nil,
				CreateAt:              0,
				CreateTxHash:          common.HexToHash("1"),
				CreateTime:            0,
				UpdateAt:              0,
				UpdateTxHash:          common.HexToHash("1"),
				UpdateTime:            0,
				Removed:               false,
			}, nil
		},
	).Times(1)
	objects, err := a.GfSpListObjectsByGVGAndBucketForGC(context.Background(), &types.GfSpListObjectsByGVGAndBucketForGCRequest{
		DstGvgId:   1,
		BucketId:   1,
		StartAfter: 0,
		Limit:      0,
	})
	assert.Nil(t, err)
	assert.Equal(t, "2222", objects.Objects[0].Object.ObjectInfo.ObjectName)
}

func TestMetadataModular_GfSpListObjectsByGVGAndBucketForGC_Success2(t *testing.T) {
	a := setup(t)
	ctrl := gomock.NewController(t)
	m := bsdb.NewMockBSDB(ctrl)
	a.baseApp.SetGfBsDB(m)
	m.EXPECT().ListObjectsByGVGAndBucketForGC(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(common.Hash, uint32, common.Hash, int) ([]*bsdb.Object, *bsdb.Bucket, error) {
			return []*bsdb.Object{
					&bsdb.Object{
						ID:                  1,
						Creator:             common.HexToAddress("0xe978A9160BC061f602fa083e9C68539C549A421D"),
						Operator:            common.HexToAddress("0xe978A9160BC061f602fa083e9C68539C549A421D"),
						Owner:               common.HexToAddress("0xe978A9160BC061f602fa083e9C68539C549A421D"),
						LocalVirtualGroupId: 0,
						BucketName:          "barry",
						ObjectName:          "2222",
						ObjectID:            common.HexToHash("2"),
						BucketID:            common.HexToHash("2"),
						PayloadSize:         0,
						Visibility:          "",
						ContentType:         "",
						CreateAt:            0,
						CreateTime:          0,
						ObjectStatus:        "",
						RedundancyType:      "",
						SourceType:          "",
						Checksums:           nil,
						LockedBalance:       common.HexToHash("2"),
						Removed:             false,
						UpdateTime:          0,
						UpdateAt:            0,
						DeleteAt:            0,
						DeleteReason:        "",
						CreateTxHash:        common.HexToHash("2"),
						UpdateTxHash:        common.HexToHash("2"),
						SealTxHash:          common.HexToHash("2"),
					},
				},
				&bsdb.Bucket{
					ID:                         848,
					Owner:                      common.HexToAddress("0x11E0A11A7A01E2E757447B52FBD7152004AC699D"),
					Operator:                   common.HexToAddress("0x11E0A11A7A01E2E757447B52FBD7152004AC699D"),
					BucketName:                 "barry",
					Visibility:                 "VISIBILITY_TYPE_PRIVATE",
					BucketID:                   common.HexToHash("0x0000000000000000000000000000000000000000000000000000000000000001"),
					SourceType:                 "SOURCE_TYPE_ORIGIN",
					CreateAt:                   0,
					CreateTime:                 0,
					CreateTxHash:               common.HexToHash("0x0F508E101FF83B79DF357212029B05D1FCC585B50D479FB7E68D6E1A68E8BDD4"),
					PaymentAddress:             common.HexToAddress("0x11E0A11A7A01E2E757447B52FBD7152004AC699D"),
					GlobalVirtualGroupFamilyID: 1,
					ChargedReadQuota:           0,
					PaymentPriceTime:           0,
					Removed:                    false,
					Status:                     "",
					DeleteAt:                   0,
					DeleteReason:               "",
					UpdateAt:                   0,
					UpdateTxHash:               common.HexToHash("0x0F508E101FF83B79DF357212029B05D1FCC585B50D479FB7E68D6E1A68E8BDD4"),
					UpdateTime:                 0,
				}, nil
		},
	).Times(1)
	m.EXPECT().GetGvgByBucketAndLvgID(gomock.Any(), gomock.Any()).DoAndReturn(
		func(common.Hash, uint32) (*bsdb.GlobalVirtualGroup, error) {
			return &bsdb.GlobalVirtualGroup{
				ID:                    1,
				GlobalVirtualGroupId:  1,
				FamilyId:              1,
				PrimarySpId:           1,
				SecondarySpIds:        []uint32{1},
				StoredSize:            0,
				VirtualPaymentAddress: common.HexToAddress("0xe978A9160BC061f602fa083e9C68539C549A421D"),
				TotalDeposit:          nil,
				CreateAt:              0,
				CreateTxHash:          common.HexToHash("1"),
				CreateTime:            0,
				UpdateAt:              0,
				UpdateTxHash:          common.HexToHash("1"),
				UpdateTime:            0,
				Removed:               false,
			}, nil
		},
	).Times(1)
	objects, err := a.GfSpListObjectsByGVGAndBucketForGC(context.Background(), &types.GfSpListObjectsByGVGAndBucketForGCRequest{
		DstGvgId:   1,
		BucketId:   1,
		StartAfter: 0,
		Limit:      11111,
	})
	assert.Nil(t, err)
	assert.Equal(t, "2222", objects.Objects[0].Object.ObjectInfo.ObjectName)
}

func TestMetadataModular_GfSpListObjectsByGVGAndBucketForGC_Failed(t *testing.T) {
	a := setup(t)
	ctrl := gomock.NewController(t)
	m := bsdb.NewMockBSDB(ctrl)
	a.baseApp.SetGfBsDB(m)
	m.EXPECT().ListObjectsByGVGAndBucketForGC(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(common.Hash, uint32, common.Hash, int) ([]*bsdb.Object, *bsdb.Bucket, error) {
			return []*bsdb.Object{
					&bsdb.Object{
						ID:                  1,
						Creator:             common.HexToAddress("0xe978A9160BC061f602fa083e9C68539C549A421D"),
						Operator:            common.HexToAddress("0xe978A9160BC061f602fa083e9C68539C549A421D"),
						Owner:               common.HexToAddress("0xe978A9160BC061f602fa083e9C68539C549A421D"),
						LocalVirtualGroupId: 0,
						BucketName:          "barry",
						ObjectName:          "2222",
						ObjectID:            common.HexToHash("2"),
						BucketID:            common.HexToHash("2"),
						PayloadSize:         0,
						Visibility:          "",
						ContentType:         "",
						CreateAt:            0,
						CreateTime:          0,
						ObjectStatus:        "",
						RedundancyType:      "",
						SourceType:          "",
						Checksums:           nil,
						LockedBalance:       common.HexToHash("2"),
						Removed:             false,
						UpdateTime:          0,
						UpdateAt:            0,
						DeleteAt:            0,
						DeleteReason:        "",
						CreateTxHash:        common.HexToHash("2"),
						UpdateTxHash:        common.HexToHash("2"),
						SealTxHash:          common.HexToHash("2"),
					},
				},
				&bsdb.Bucket{
					ID:                         848,
					Owner:                      common.HexToAddress("0x11E0A11A7A01E2E757447B52FBD7152004AC699D"),
					Operator:                   common.HexToAddress("0x11E0A11A7A01E2E757447B52FBD7152004AC699D"),
					BucketName:                 "barry",
					Visibility:                 "VISIBILITY_TYPE_PRIVATE",
					BucketID:                   common.HexToHash("0x0000000000000000000000000000000000000000000000000000000000000001"),
					SourceType:                 "SOURCE_TYPE_ORIGIN",
					CreateAt:                   0,
					CreateTime:                 0,
					CreateTxHash:               common.HexToHash("0x0F508E101FF83B79DF357212029B05D1FCC585B50D479FB7E68D6E1A68E8BDD4"),
					PaymentAddress:             common.HexToAddress("0x11E0A11A7A01E2E757447B52FBD7152004AC699D"),
					GlobalVirtualGroupFamilyID: 1,
					ChargedReadQuota:           0,
					PaymentPriceTime:           0,
					Removed:                    false,
					Status:                     "",
					DeleteAt:                   0,
					DeleteReason:               "",
					UpdateAt:                   0,
					UpdateTxHash:               common.HexToHash("0x0F508E101FF83B79DF357212029B05D1FCC585B50D479FB7E68D6E1A68E8BDD4"),
					UpdateTime:                 0,
				}, nil
		},
	).Times(1)
	m.EXPECT().GetGvgByBucketAndLvgID(gomock.Any(), gomock.Any()).DoAndReturn(
		func(common.Hash, uint32) (*bsdb.GlobalVirtualGroup, error) {
			return nil, ErrExceedRequest
		},
	).Times(1)
	_, err := a.GfSpListObjectsByGVGAndBucketForGC(context.Background(), &types.GfSpListObjectsByGVGAndBucketForGCRequest{
		DstGvgId:   1,
		BucketId:   1,
		StartAfter: 0,
		Limit:      11111,
	})
	assert.NotNil(t, err)
}

func TestMetadataModular_GfSpListObjectsByGVGAndBucketForGC_Failed2(t *testing.T) {
	a := setup(t)
	ctrl := gomock.NewController(t)
	m := bsdb.NewMockBSDB(ctrl)
	a.baseApp.SetGfBsDB(m)
	m.EXPECT().ListObjectsByGVGAndBucketForGC(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(common.Hash, uint32, common.Hash, int) ([]*bsdb.Object, *bsdb.Bucket, error) {
			return nil, nil, ErrExceedRequest
		},
	).Times(1)
	_, err := a.GfSpListObjectsByGVGAndBucketForGC(context.Background(), &types.GfSpListObjectsByGVGAndBucketForGCRequest{
		DstGvgId:   1,
		BucketId:   1,
		StartAfter: 0,
		Limit:      11111,
	})
	assert.NotNil(t, err)
}

func TestMetadataModular_GfSpListObjectsByGVGAndBucketForGC_Failed3(t *testing.T) {
	a := setup(t)
	ctrl := gomock.NewController(t)
	m := bsdb.NewMockBSDB(ctrl)
	a.baseApp.SetGfBsDB(m)
	m.EXPECT().ListObjectsByGVGAndBucketForGC(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(common.Hash, uint32, common.Hash, int) ([]*bsdb.Object, *bsdb.Bucket, error) {
			return nil, nil, gorm.ErrRecordNotFound
		},
	).Times(1)
	_, err := a.GfSpListObjectsByGVGAndBucketForGC(context.Background(), &types.GfSpListObjectsByGVGAndBucketForGCRequest{
		DstGvgId:   1,
		BucketId:   1,
		StartAfter: 0,
		Limit:      11111,
	})
	assert.NotNil(t, err)
}

func TestMetadataModular_GfSpListObjectsInGVG_Success(t *testing.T) {
	a := setup(t)
	ctrl := gomock.NewController(t)
	m := bsdb.NewMockBSDB(ctrl)
	a.baseApp.SetGfBsDB(m)
	m.EXPECT().ListObjectsInGVG(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(uint32, common.Hash, int) ([]*bsdb.Object, *bsdb.Bucket, error) {
			return []*bsdb.Object{
					&bsdb.Object{
						ID:                  1,
						Creator:             common.HexToAddress("0xe978A9160BC061f602fa083e9C68539C549A421D"),
						Operator:            common.HexToAddress("0xe978A9160BC061f602fa083e9C68539C549A421D"),
						Owner:               common.HexToAddress("0xe978A9160BC061f602fa083e9C68539C549A421D"),
						LocalVirtualGroupId: 0,
						BucketName:          "barry",
						ObjectName:          "2222",
						ObjectID:            common.HexToHash("2"),
						BucketID:            common.HexToHash("2"),
						PayloadSize:         0,
						Visibility:          "",
						ContentType:         "",
						CreateAt:            0,
						CreateTime:          0,
						ObjectStatus:        "",
						RedundancyType:      "",
						SourceType:          "",
						Checksums:           nil,
						LockedBalance:       common.HexToHash("2"),
						Removed:             false,
						UpdateTime:          0,
						UpdateAt:            0,
						DeleteAt:            0,
						DeleteReason:        "",
						CreateTxHash:        common.HexToHash("2"),
						UpdateTxHash:        common.HexToHash("2"),
						SealTxHash:          common.HexToHash("2"),
					},
				},
				&bsdb.Bucket{
					ID:                         848,
					Owner:                      common.HexToAddress("0x11E0A11A7A01E2E757447B52FBD7152004AC699D"),
					Operator:                   common.HexToAddress("0x11E0A11A7A01E2E757447B52FBD7152004AC699D"),
					BucketName:                 "barry",
					Visibility:                 "VISIBILITY_TYPE_PRIVATE",
					BucketID:                   common.HexToHash("0x0000000000000000000000000000000000000000000000000000000000000001"),
					SourceType:                 "SOURCE_TYPE_ORIGIN",
					CreateAt:                   0,
					CreateTime:                 0,
					CreateTxHash:               common.HexToHash("0x0F508E101FF83B79DF357212029B05D1FCC585B50D479FB7E68D6E1A68E8BDD4"),
					PaymentAddress:             common.HexToAddress("0x11E0A11A7A01E2E757447B52FBD7152004AC699D"),
					GlobalVirtualGroupFamilyID: 1,
					ChargedReadQuota:           0,
					PaymentPriceTime:           0,
					Removed:                    false,
					Status:                     "",
					DeleteAt:                   0,
					DeleteReason:               "",
					UpdateAt:                   0,
					UpdateTxHash:               common.HexToHash("0x0F508E101FF83B79DF357212029B05D1FCC585B50D479FB7E68D6E1A68E8BDD4"),
					UpdateTime:                 0,
				}, nil
		},
	).Times(1)
	m.EXPECT().GetGvgByBucketAndLvgID(gomock.Any(), gomock.Any()).DoAndReturn(
		func(common.Hash, uint32) (*bsdb.GlobalVirtualGroup, error) {
			return &bsdb.GlobalVirtualGroup{
				ID:                    1,
				GlobalVirtualGroupId:  1,
				FamilyId:              1,
				PrimarySpId:           1,
				SecondarySpIds:        []uint32{1},
				StoredSize:            0,
				VirtualPaymentAddress: common.HexToAddress("0xe978A9160BC061f602fa083e9C68539C549A421D"),
				TotalDeposit:          nil,
				CreateAt:              0,
				CreateTxHash:          common.HexToHash("1"),
				CreateTime:            0,
				UpdateAt:              0,
				UpdateTxHash:          common.HexToHash("1"),
				UpdateTime:            0,
				Removed:               false,
			}, nil
		},
	).Times(1)
	objects, err := a.GfSpListObjectsInGVG(context.Background(), &types.GfSpListObjectsInGVGRequest{
		GvgId:      1,
		StartAfter: 0,
		Limit:      0,
	})
	assert.Nil(t, err)
	assert.Equal(t, "2222", objects.Objects[0].Object.ObjectInfo.ObjectName)
}

func TestMetadataModular_GfSpListObjectsInGVG_Success2(t *testing.T) {
	a := setup(t)
	ctrl := gomock.NewController(t)
	m := bsdb.NewMockBSDB(ctrl)
	a.baseApp.SetGfBsDB(m)
	m.EXPECT().ListObjectsInGVG(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(uint32, common.Hash, int) ([]*bsdb.Object, []*bsdb.Bucket, error) {
			return []*bsdb.Object{
					&bsdb.Object{
						ID:                  1,
						Creator:             common.HexToAddress("0xe978A9160BC061f602fa083e9C68539C549A421D"),
						Operator:            common.HexToAddress("0xe978A9160BC061f602fa083e9C68539C549A421D"),
						Owner:               common.HexToAddress("0xe978A9160BC061f602fa083e9C68539C549A421D"),
						LocalVirtualGroupId: 0,
						BucketName:          "barry",
						ObjectName:          "2222",
						ObjectID:            common.HexToHash("2"),
						BucketID:            common.HexToHash("1"),
						PayloadSize:         0,
						Visibility:          "",
						ContentType:         "",
						CreateAt:            0,
						CreateTime:          0,
						ObjectStatus:        "",
						RedundancyType:      "",
						SourceType:          "",
						Checksums:           nil,
						LockedBalance:       common.HexToHash("2"),
						Removed:             false,
						UpdateTime:          0,
						UpdateAt:            0,
						DeleteAt:            0,
						DeleteReason:        "",
						CreateTxHash:        common.HexToHash("2"),
						UpdateTxHash:        common.HexToHash("2"),
						SealTxHash:          common.HexToHash("2"),
					},
				}, []*bsdb.Bucket{
					&bsdb.Bucket{
						ID:                         848,
						Owner:                      common.HexToAddress("0x11E0A11A7A01E2E757447B52FBD7152004AC699D"),
						Operator:                   common.HexToAddress("0x11E0A11A7A01E2E757447B52FBD7152004AC699D"),
						BucketName:                 "barry",
						Visibility:                 "VISIBILITY_TYPE_PRIVATE",
						BucketID:                   common.HexToHash("0x0000000000000000000000000000000000000000000000000000000000000001"),
						SourceType:                 "SOURCE_TYPE_ORIGIN",
						CreateAt:                   0,
						CreateTime:                 0,
						CreateTxHash:               common.HexToHash("0x0F508E101FF83B79DF357212029B05D1FCC585B50D479FB7E68D6E1A68E8BDD4"),
						PaymentAddress:             common.HexToAddress("0x11E0A11A7A01E2E757447B52FBD7152004AC699D"),
						GlobalVirtualGroupFamilyID: 1,
						ChargedReadQuota:           0,
						PaymentPriceTime:           0,
						Removed:                    false,
						Status:                     "",
						DeleteAt:                   0,
						DeleteReason:               "",
						UpdateAt:                   0,
						UpdateTxHash:               common.HexToHash("0x0F508E101FF83B79DF357212029B05D1FCC585B50D479FB7E68D6E1A68E8BDD4"),
						UpdateTime:                 0,
					},
				}, nil
		},
	).Times(1)
	m.EXPECT().GetGvgByBucketAndLvgID(gomock.Any(), gomock.Any()).DoAndReturn(
		func(common.Hash, uint32) (*bsdb.GlobalVirtualGroup, error) {
			return &bsdb.GlobalVirtualGroup{
				ID:                    1,
				GlobalVirtualGroupId:  1,
				FamilyId:              1,
				PrimarySpId:           1,
				SecondarySpIds:        []uint32{1},
				StoredSize:            0,
				VirtualPaymentAddress: common.HexToAddress("0xe978A9160BC061f602fa083e9C68539C549A421D"),
				TotalDeposit:          nil,
				CreateAt:              0,
				CreateTxHash:          common.HexToHash("1"),
				CreateTime:            0,
				UpdateAt:              0,
				UpdateTxHash:          common.HexToHash("1"),
				UpdateTime:            0,
				Removed:               false,
			}, nil
		},
	).Times(1)
	objects, err := a.GfSpListObjectsInGVG(context.Background(), &types.GfSpListObjectsInGVGRequest{
		GvgId:      1,
		StartAfter: 0,
		Limit:      11111,
	})
	assert.Nil(t, err)
	assert.Equal(t, "2222", objects.Objects[0].Object.ObjectInfo.ObjectName)
}

func TestMetadataModular_GfSpListObjectsInGVG_Failed(t *testing.T) {
	a := setup(t)
	ctrl := gomock.NewController(t)
	m := bsdb.NewMockBSDB(ctrl)
	a.baseApp.SetGfBsDB(m)
	m.EXPECT().ListObjectsInGVG(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(uint32, common.Hash, int) ([]*bsdb.Object, *bsdb.Bucket, error) {
			return []*bsdb.Object{
					&bsdb.Object{
						ID:                  1,
						Creator:             common.HexToAddress("0xe978A9160BC061f602fa083e9C68539C549A421D"),
						Operator:            common.HexToAddress("0xe978A9160BC061f602fa083e9C68539C549A421D"),
						Owner:               common.HexToAddress("0xe978A9160BC061f602fa083e9C68539C549A421D"),
						LocalVirtualGroupId: 0,
						BucketName:          "barry",
						ObjectName:          "2222",
						ObjectID:            common.HexToHash("2"),
						BucketID:            common.HexToHash("2"),
						PayloadSize:         0,
						Visibility:          "",
						ContentType:         "",
						CreateAt:            0,
						CreateTime:          0,
						ObjectStatus:        "",
						RedundancyType:      "",
						SourceType:          "",
						Checksums:           nil,
						LockedBalance:       common.HexToHash("2"),
						Removed:             false,
						UpdateTime:          0,
						UpdateAt:            0,
						DeleteAt:            0,
						DeleteReason:        "",
						CreateTxHash:        common.HexToHash("2"),
						UpdateTxHash:        common.HexToHash("2"),
						SealTxHash:          common.HexToHash("2"),
					},
				},
				&bsdb.Bucket{
					ID:                         848,
					Owner:                      common.HexToAddress("0x11E0A11A7A01E2E757447B52FBD7152004AC699D"),
					Operator:                   common.HexToAddress("0x11E0A11A7A01E2E757447B52FBD7152004AC699D"),
					BucketName:                 "barry",
					Visibility:                 "VISIBILITY_TYPE_PRIVATE",
					BucketID:                   common.HexToHash("0x0000000000000000000000000000000000000000000000000000000000000001"),
					SourceType:                 "SOURCE_TYPE_ORIGIN",
					CreateAt:                   0,
					CreateTime:                 0,
					CreateTxHash:               common.HexToHash("0x0F508E101FF83B79DF357212029B05D1FCC585B50D479FB7E68D6E1A68E8BDD4"),
					PaymentAddress:             common.HexToAddress("0x11E0A11A7A01E2E757447B52FBD7152004AC699D"),
					GlobalVirtualGroupFamilyID: 1,
					ChargedReadQuota:           0,
					PaymentPriceTime:           0,
					Removed:                    false,
					Status:                     "",
					DeleteAt:                   0,
					DeleteReason:               "",
					UpdateAt:                   0,
					UpdateTxHash:               common.HexToHash("0x0F508E101FF83B79DF357212029B05D1FCC585B50D479FB7E68D6E1A68E8BDD4"),
					UpdateTime:                 0,
				}, nil
		},
	).Times(1)
	m.EXPECT().GetGvgByBucketAndLvgID(gomock.Any(), gomock.Any()).DoAndReturn(
		func(common.Hash, uint32) (*bsdb.GlobalVirtualGroup, error) {
			return nil, ErrExceedRequest
		},
	).Times(1)
	_, err := a.GfSpListObjectsInGVG(context.Background(), &types.GfSpListObjectsInGVGRequest{
		GvgId:      1,
		StartAfter: 0,
		Limit:      11111,
	})
	assert.NotNil(t, err)
}

func TestMetadataModular_GfSpListObjectsInGVG_Failed2(t *testing.T) {
	a := setup(t)
	ctrl := gomock.NewController(t)
	m := bsdb.NewMockBSDB(ctrl)
	a.baseApp.SetGfBsDB(m)
	m.EXPECT().ListObjectsInGVG(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(uint32, common.Hash, int) ([]*bsdb.Object, *bsdb.Bucket, error) {
			return nil, nil, ErrExceedRequest
		},
	).Times(1)
	_, err := a.GfSpListObjectsInGVG(context.Background(), &types.GfSpListObjectsInGVGRequest{
		GvgId:      1,
		StartAfter: 0,
		Limit:      11111,
	})
	assert.NotNil(t, err)
}

// TestMetadataModular_GfSpListObjectsByBucketName_OnlyOwnerSeesPrivateObjects pins the
// visibility decision. A caller that does not own the bucket must be given the
// public-only listing, and an unauthenticated caller must never be treated as the owner.
func TestMetadataModular_GfSpListObjectsByBucketName_OnlyOwnerSeesPrivateObjects(t *testing.T) {
	const owner = "0xe978A9160BC061f602fa083e9C68539C549A421D"
	cases := []struct {
		name               string
		accountID          string
		wantIncludePrivate bool
	}{
		{name: "the bucket owner", accountID: owner, wantIncludePrivate: true},
		{name: "the bucket owner in lower case", accountID: strings.ToLower(owner), wantIncludePrivate: true},
		{name: "another account", accountID: "0x1000000000000000000000000000000000000001", wantIncludePrivate: false},
		{name: "no account at all", accountID: "", wantIncludePrivate: false},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			a := setup(t)
			ctrl := gomock.NewController(t)
			m := bsdb.NewMockBSDB(ctrl)
			a.baseApp.SetGfBsDB(m)
			m.EXPECT().GetBucketByName(gomock.Any(), gomock.Any()).
				Return(&bsdb.Bucket{BucketName: "barry", Owner: common.HexToAddress(owner)}, nil).AnyTimes()

			var gotIncludePrivate bool
			m.EXPECT().ListObjectsByBucketName(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
				DoAndReturn(func(_, _, _, _ string, _ int, _, includePrivate bool) ([]*bsdb.ListObjectsResult, error) {
					gotIncludePrivate = includePrivate
					return nil, nil
				}).Times(1)

			_, err := a.GfSpListObjectsByBucketName(context.Background(), &types.GfSpListObjectsByBucketNameRequest{
				BucketName: "barry",
				AccountId:  tt.accountID,
			})
			assert.Nil(t, err)
			assert.Equal(t, tt.wantIncludePrivate, gotIncludePrivate)
		})
	}
}
