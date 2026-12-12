from paddleocr import PaddleOCR
from PIL import Image
Image.new("RGB", (400, 200), "white").save("/tmp/a.jpg")
PaddleOCR(text_detection_model_name="PP-OCRv5_mobile_det", text_recognition_model_name="latin_PP-OCRv5_mobile_rec",
          use_doc_orientation_classify=False, use_doc_unwarping=False, use_textline_orientation=False, enable_mkldnn=False).predict("/tmp/a.jpg")
