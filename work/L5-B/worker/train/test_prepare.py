from train.prepare_cardd import NAMES, coco_to_yolo
from train.prepare_carparts import DST_NAMES, remap_label_text


def test_coco_to_yolo():
    coco = {
        "categories": [{"id": 1, "name": "dent"}, {"id": 4, "name": "glass shatter"}],
        "images": [{"id": 7, "file_name": "a.jpg", "width": 200, "height": 100}, {"id": 8, "file_name": "b.jpg", "width": 10, "height": 10}],
        "annotations": [
            {"image_id": 7, "category_id": 4, "segmentation": [[0, 0, 100, 0, 100, 50], [10, 10, 20, 10]], "iscrowd": 0},
            {"image_id": 7, "category_id": 1, "segmentation": {"counts": "rle"}, "iscrowd": 1},
        ],
    }
    out = coco_to_yolo(coco)
    assert out["b.jpg"] == []
    assert out["a.jpg"] == [f"{NAMES.index('glass_shatter')} 0.000000 0.000000 0.500000 0.000000 0.500000 0.500000"]


def test_carparts_remap():
    # 11 = front_left_door -> front_door ; 18 = object -> dropped ; 19 = right_mirror -> mirror
    txt = "11 0.1 0.1 0.2 0.1 0.2 0.2\n18 0.5 0.5 0.6 0.5 0.6 0.6\n19 0.3 0.3 0.4 0.3 0.4 0.4\n"
    out = remap_label_text(txt).splitlines()
    assert [int(l.split()[0]) for l in out] == [DST_NAMES.index("front_door"), DST_NAMES.index("mirror")]
    assert remap_label_text("18 0 0 1 0 1 1\n") == ""
